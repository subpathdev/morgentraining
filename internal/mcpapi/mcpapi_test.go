package mcpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/subpathdev/morgentraining/internal/training"
)

var update = flag.Bool("update", false, "rewrite api/mcp-tools.json from the registered tools")

// fakeDomain returns canned answers and records what the tools passed in.
type fakeDomain struct {
	today     training.Date
	roster    []training.PersonPlan
	session   training.Session
	stats     training.Stats
	plans     []training.PlanVersion
	exercises []training.Exercise
	saved     training.PlanResult
	created   bool
	err       error

	gotKey    string
	gotDay    training.Date
	gotRound  training.RoundInput
	gotPerson training.PersonImport
	gotPlan   training.PlanImport
}

func (f *fakeDomain) Today() training.Date { return f.today }

func (f *fakeDomain) Session(_ context.Context, key string, day training.Date) (training.Session, error) {
	f.gotKey, f.gotDay = key, day
	return f.session, f.err
}

func (f *fakeDomain) RecordRound(_ context.Context, key string, in training.RoundInput) (training.Stats, error) {
	f.gotKey, f.gotRound = key, in
	return f.stats, f.err
}

func (f *fakeDomain) Stats(_ context.Context, key string, day training.Date) (training.Stats, error) {
	f.gotKey, f.gotDay = key, day
	return f.stats, f.err
}

func (f *fakeDomain) Roster(_ context.Context, day training.Date) ([]training.PersonPlan, error) {
	f.gotDay = day
	return f.roster, f.err
}

func (f *fakeDomain) SavePerson(_ context.Context, p training.PersonImport) (bool, error) {
	f.gotPerson = p
	return f.created, f.err
}

func (f *fakeDomain) Plans(context.Context) ([]training.PlanVersion, error) { return f.plans, f.err }

func (f *fakeDomain) Plan(_ context.Context, key string) (training.PlanVersion, error) {
	f.gotKey = key
	if f.err != nil {
		return training.PlanVersion{}, f.err
	}
	return f.plans[0], nil
}

func (f *fakeDomain) ImportPlan(_ context.Context, imp training.PlanImport) (training.PlanResult, error) {
	f.gotPlan = imp
	return f.saved, f.err
}

func (f *fakeDomain) Exercises(context.Context) ([]training.Exercise, error) {
	return f.exercises, f.err
}

func day(s string) training.Date {
	d, err := training.ParseDate(s)
	if err != nil {
		panic(err)
	}
	return d
}

// samplePlan has a block with an exercise, an in-block rest, a step with its own name, and a variant.
func samplePlan() training.PlanVersion {
	return training.PlanVersion{
		ID: 9, PlanKey: "morgen-5", Version: 2, Names: training.Text{"de": "5 Minuten morgens"},
		Blocks: []training.BlockSpec{
			{Names: training.Text{"de": "Wandsitzen"}, Summaries: training.Text{"de": "2 × 25 s"}, Steps: []training.StepSpec{
				{Exercise: "wall-sit", Seconds: 25, Names: training.Text{"de": "Wandsitzen 1 von 2"}},
				{Exercise: "short-break", Seconds: 10},
				{Exercise: "wall-sit", Seconds: 25},
			}},
			{Names: training.Text{"de": "Liegestütze"}, Steps: []training.StepSpec{{Exercise: "push-up", Seconds: 60, Variant: "knees"}}},
		},
		Exercises: map[string]training.Exercise{
			"wall-sit":    {Key: "wall-sit", Kind: training.KindExercise, Names: training.Text{"de": "Wandsitzen"}, Cues: training.Text{"de": "Rücken an die Wand"}},
			"short-break": {Key: "short-break", Kind: training.KindRest, Names: training.Text{"de": "Kurze Pause"}},
			"push-up":     {Key: "push-up", Kind: training.KindExercise, Names: training.Text{"de": "Liegestütze"}, Variants: map[string]training.Text{"knees": {"de": "auf den Knien"}}},
		},
	}
}

func sampleSession() training.Session {
	return training.Session{
		Person: training.Person{Key: "jan", Name: "Jan", Language: "de"},
		Plan:   training.SessionPlan{Key: "morgen-5", Name: "5 Minuten morgens", Version: 2, VersionID: 9, TotalSeconds: 35},
		Blocks: []training.Block{{Name: "Wandsitzen", Seconds: 35, Steps: []training.Step{
			{Kind: training.KindExercise, Name: "Wandsitzen 1 von 2", Seconds: 25},
			{Kind: training.KindRest, Name: "Kurze Pause", Cue: "Beine ausschütteln", Seconds: 10},
		}}},
		Stats: training.Stats{Streak: 3, TotalDays: 10, DoneToday: true},
	}
}

// connect runs the server in memory and returns a client session. The SDK checks
// every tool output against the tool's outputSchema before sending it, so an
// output that doesn't match its schema fails the call (and the test).
func connect(t *testing.T, svc Domain, log *slog.Logger) *mcp.ClientSession {
	t.Helper()
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := newServer(svc, "test", log).Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// call calls a tool and returns its structured output as JSON, or the error text
// if the tool reported an error. A protocol error fails the test.
func call(t *testing.T, cs *mcp.ClientSession, name string, args any) (out string, toolErr string) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if res.IsError {
		return "", res.Content[0].(*mcp.TextContent).Text
	}
	data, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	return string(data), ""
}

func TestToolsMatchSnapshot(t *testing.T) {
	cs := connect(t, &fakeDomain{}, nil)
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.MarshalIndent(res.Tools, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	path := filepath.Join("..", "..", "api", "mcp-tools.json")
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("tools/list differs from %s. If the change is intended, run\n\tgo test ./internal/mcpapi -run TestToolsMatchSnapshot -update\nand review the diff.\ngot:\n%s", path, got)
	}
}

func TestToolsMapToTheDomain(t *testing.T) {
	cases := []struct {
		name  string
		tool  string
		args  any
		fake  fakeDomain
		want  string                        // structured output
		check func(*testing.T, *fakeDomain) // what reached the domain
	}{
		{
			name: "list_people with plans, today by default", tool: "list_people", args: map[string]any{},
			fake: fakeDomain{today: day("2026-11-30"), roster: []training.PersonPlan{
				{Person: training.Person{Key: "jan", Name: "Jan", Language: "de"}, PlanKey: "morgen-5"},
				{Person: training.Person{Key: "mariana", Name: "Mariana", Language: "en"}},
			}},
			want: `{"people":[{"key":"jan","language":"de","name":"Jan","plan":"morgen-5"},{"key":"mariana","language":"en","name":"Mariana"}]}`,
			check: func(t *testing.T, f *fakeDomain) {
				if f.gotDay != day("2026-11-30") {
					t.Errorf("day %s", f.gotDay)
				}
			},
		},
		{
			name: "list_people with no people is an empty list", tool: "list_people", args: map[string]any{"date": "2026-11-01"},
			fake: fakeDomain{roster: []training.PersonPlan{}}, want: `{"people":[]}`,
		},
		{
			name: "update_person adds", tool: "update_person",
			args: map[string]any{"key": "mariana", "name": "Mariana", "language": "en", "plan": "morgen-5"},
			fake: fakeDomain{created: true},
			want: `{"created":true,"person":{"key":"mariana","language":"en","name":"Mariana","plan":"morgen-5"}}`,
			check: func(t *testing.T, f *fakeDomain) {
				want := training.PersonImport{Person: training.Person{Key: "mariana", Name: "Mariana", Language: "en"}, Plan: "morgen-5"}
				if f.gotPerson != want {
					t.Errorf("person %+v", f.gotPerson)
				}
			},
		},
		{
			name: "list_plans", tool: "list_plans", args: map[string]any{},
			fake: fakeDomain{plans: []training.PlanVersion{samplePlan()}},
			want: `{"plans":[{"key":"morgen-5","names":{"de":"5 Minuten morgens"},"totalSeconds":120,"version":2}]}`,
		},
		{
			name: "get_plan in the editable form", tool: "get_plan", args: map[string]any{"key": "morgen-5"},
			fake: fakeDomain{plans: []training.PlanVersion{samplePlan()}},
			want: `{"key":"morgen-5","plan":{"blocks":[` +
				`{"names":{"de":"Wandsitzen"},"steps":[{"exercise":"wall-sit","names":{"de":"Wandsitzen 1 von 2"},"seconds":25},{"exercise":"short-break","seconds":10},{"exercise":"wall-sit","seconds":25}],"summary":{"de":"2 × 25 s"}},` +
				`{"names":{"de":"Liegestütze"},"steps":[{"exercise":"push-up","seconds":60,"variant":"knees"}]}],` +
				`"exercises":[{"cues":{"de":"Rücken an die Wand"},"key":"wall-sit","kind":"exercise","names":{"de":"Wandsitzen"}},` +
				`{"key":"short-break","kind":"rest","names":{"de":"Kurze Pause"}},` +
				`{"key":"push-up","kind":"exercise","names":{"de":"Liegestütze"},"variants":{"knees":{"de":"auf den Knien"}}}],` +
				`"names":{"de":"5 Minuten morgens"}},"totalSeconds":120,"version":2}`,
		},
		{
			name: "update_plan creates version 1", tool: "update_plan",
			args: map[string]any{"key": "short", "plan": map[string]any{
				"names":     map[string]any{"de": "Kurz"},
				"exercises": []any{map[string]any{"key": "jump", "names": map[string]any{"de": "Hampelmann"}}},
				"blocks": []any{map[string]any{"names": map[string]any{"de": "Block"}, "steps": []any{
					map[string]any{"exercise": "jump", "seconds": 30},
				}}},
			}},
			fake: fakeDomain{saved: training.PlanResult{PlanKey: "short", Version: 1, Created: true}},
			want: `{"changed":true,"created":true,"key":"short","version":1}`,
			check: func(t *testing.T, f *fakeDomain) {
				p := f.gotPlan
				if p.Plan.Key != "short" || p.Plan.Blocks[0].Steps[0].Seconds != 30 || p.Plan.Blocks[0].Summaries != nil {
					t.Errorf("plan %+v", p.Plan)
				}
				if len(p.Exercises) != 1 || p.Exercises[0].Kind != training.KindExercise {
					t.Errorf("an exercise without kind is an exercise: %+v", p.Exercises)
				}
			},
		},
		{
			name: "update_plan unchanged", tool: "update_plan",
			args: map[string]any{"key": "morgen-5", "plan": map[string]any{
				"names":  map[string]any{"de": "x"},
				"blocks": []any{map[string]any{"names": map[string]any{"de": "B"}, "steps": []any{map[string]any{"exercise": "a", "seconds": 1}}}},
			}},
			fake: fakeDomain{saved: training.PlanResult{PlanKey: "morgen-5", Version: 4}},
			want: `{"changed":false,"created":false,"key":"morgen-5","version":4}`,
		},
		{
			name: "list_exercises", tool: "list_exercises", args: map[string]any{},
			fake: fakeDomain{exercises: []training.Exercise{{Key: "breath", Kind: training.KindBreath, Names: training.Text{"de": "Atmen"}}}},
			want: `{"exercises":[{"key":"breath","kind":"breath","names":{"de":"Atmen"}}]}`,
		},
		{
			name: "today_plan for a given day", tool: "today_plan", args: map[string]any{"person": "jan", "date": "2026-11-22"},
			fake: fakeDomain{session: sampleSession()},
			want: `{"blocks":[{"name":"Wandsitzen","seconds":35,"steps":[{"cue":"","kind":"exercise","name":"Wandsitzen 1 von 2","seconds":25},{"cue":"Beine ausschütteln","kind":"rest","name":"Kurze Pause","seconds":10}],"summary":""}],` +
				`"person":{"key":"jan","language":"de","name":"Jan","plan":"morgen-5"},` +
				`"plan":{"key":"morgen-5","name":"5 Minuten morgens","totalSeconds":35,"version":2,"versionId":9},` +
				`"stats":{"doneToday":true,"streak":3,"totalDays":10}}`,
			check: func(t *testing.T, f *fakeDomain) {
				if f.gotKey != "jan" || f.gotDay != day("2026-11-22") {
					t.Errorf("asked for %s on %s", f.gotKey, f.gotDay)
				}
			},
		},
		{
			name: "log_round", tool: "log_round",
			args: map[string]any{"person": "jan", "planVersionId": 9, "date": "2026-11-22", "startedAt": "2026-11-22T06:45:00+01:00", "completed": true, "skippedSteps": []int{1}},
			fake: fakeDomain{stats: training.Stats{Streak: 1, TotalDays: 1, DoneToday: true}},
			want: `{"doneToday":true,"streak":1,"totalDays":1}`,
			check: func(t *testing.T, f *fakeDomain) {
				r := f.gotRound
				if f.gotKey != "jan" || r.PlanVersionID != 9 || r.Date != day("2026-11-22") || !r.Completed ||
					r.StartedAt.UTC().Hour() != 5 || len(r.SkippedSteps) != 1 || r.SkippedSteps[0] != 1 {
					t.Errorf("round %+v", r)
				}
			},
		},
		{
			name: "streak, today by default", tool: "streak", args: map[string]any{"person": "jan"},
			fake: fakeDomain{today: day("2026-11-30"), stats: training.Stats{Streak: 5, TotalDays: 7}},
			want: `{"doneToday":false,"streak":5,"totalDays":7}`,
			check: func(t *testing.T, f *fakeDomain) {
				if f.gotKey != "jan" || f.gotDay != day("2026-11-30") {
					t.Errorf("asked for %s on %s", f.gotKey, f.gotDay)
				}
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fake := c.fake
			out, toolErr := call(t, connect(t, &fake, nil), c.tool, c.args)
			if toolErr != "" {
				t.Fatalf("tool error: %s", toolErr)
			}
			if out != c.want {
				t.Fatalf("output\n got %s\nwant %s", out, c.want)
			}
			if c.check != nil {
				c.check(t, &fake)
			}
		})
	}
}

func TestErrorsAreToolErrors(t *testing.T) {
	invalid := &training.ValidationError{Problems: []string{"person x: unknown plan \"nope\""}}
	cases := []struct {
		name   string
		tool   string
		args   any
		err    error
		want   string // part of the error text
		logged bool
	}{
		{"domain rule", "update_person", map[string]any{"key": "x", "name": "X", "language": "en", "plan": "nope"}, invalid, `unknown plan "nope"`, false},
		{"unknown plan", "get_plan", map[string]any{"key": "nope"}, fmt.Errorf("plan nope: %w", training.ErrNotFound), "plan nope: not found", false},
		{"wrapped not found", "today_plan", map[string]any{"person": "nobody"}, errors.Join(errors.New("person nobody"), training.ErrNotFound), "not found", false},
		{"storage failure is hidden", "list_plans", map[string]any{}, errors.New("disk on fire"), "internal error", true},
		{"key pattern", "get_plan", map[string]any{"key": "Not A Key"}, nil, "validating", false},
		{"unknown field", "streak", map[string]any{"person": "jan", "extra": 1}, nil, "extra", false},
		{"seconds out of range", "update_plan", map[string]any{"key": "p", "plan": map[string]any{
			"names":  map[string]any{"de": "x"},
			"blocks": []any{map[string]any{"names": map[string]any{"de": "B"}, "steps": []any{map[string]any{"exercise": "a", "seconds": 0}}}},
		}}, nil, "validating", false},
		{"impossible date", "streak", map[string]any{"person": "jan", "date": "2026-13-45"}, nil, `date "2026-13-45": use YYYY-MM-DD`, false},
		{"bad startedAt", "log_round", map[string]any{"person": "jan", "planVersionId": 1, "date": "2026-11-22", "completed": true, "startedAt": "6:45"}, nil, "startedAt", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var logs bytes.Buffer
			fake := &fakeDomain{err: c.err, plans: []training.PlanVersion{samplePlan()}}
			cs := connect(t, fake, slog.New(slog.NewTextHandler(&logs, nil)))
			_, toolErr := call(t, cs, c.tool, c.args)
			if !strings.Contains(toolErr, c.want) {
				t.Fatalf("error %q, want it to contain %q", toolErr, c.want)
			}
			if got := strings.Contains(logs.String(), "mcp tool failed"); got != c.logged {
				t.Fatalf("logged: %v, want %v\n%s", got, c.logged, logs.String())
			}
			if c.logged && strings.Contains(toolErr, "disk") {
				t.Fatalf("detail leaked to the client: %s", toolErr)
			}
		})
	}
}

func TestCallsAreLogged(t *testing.T) {
	var logs bytes.Buffer
	cs := connect(t, &fakeDomain{err: training.ErrNotFound}, slog.New(slog.NewTextHandler(&logs, nil)))
	call(t, cs, "streak", map[string]any{"person": "jan"})
	if !strings.Contains(logs.String(), "method=tools/call") || !strings.Contains(logs.String(), "tool=streak") || !strings.Contains(logs.String(), "toolError=true") {
		t.Fatalf("log: %s", logs.String())
	}
}

// TestHTTP runs the real handler: the SDK client over Streamable HTTP works,
// and a cross-origin browser request is refused.
func TestHTTP(t *testing.T) {
	h, err := New(&fakeDomain{stats: training.Stats{Streak: 2}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()

	ctx := context.Background()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).
		Connect(ctx, &mcp.StreamableClientTransport{Endpoint: srv.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()
	if out, toolErr := call(t, cs, "streak", map[string]any{"person": "jan"}); !strings.Contains(out, `"streak":2`) {
		t.Fatalf("over HTTP: %s %s", out, toolErr)
	}

	init := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"x","version":"0"}}}`
	req, _ := http.NewRequest("POST", srv.URL, strings.NewReader(init))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin request: %d, want 403", resp.StatusCode)
	}
}
