package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestEndToEnd wires the real pieces together: embedded seed, SQLite, service,
// HTTP handler and page. The details are tested in each package.
func TestEndToEnd(t *testing.T) {
	ctx := context.Background()
	cfg := config{
		DBPath:   filepath.Join(t.TempDir(), "e2e.db"),
		TimeZone: "UTC",
		Stdout:   io.Discard,
		Stderr:   io.Discard,
		Now:      func() time.Time { return time.Date(2026, 11, 22, 6, 0, 0, 0, time.UTC) },
	}
	a, err := newApp(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := a.handlers(ctx); err != nil { // first start seeds
		t.Fatal(err)
	}
	hs, err := a.handlers(ctx) // second start: seeding is a no-op
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(hs.web)
	defer srv.Close()

	var sess struct {
		Plan struct {
			VersionID    int64 `json:"versionId"`
			TotalSeconds int   `json:"totalSeconds"`
		} `json:"plan"`
	}
	get(t, srv.URL+"/api/people/jan/today", &sess)
	if sess.Plan.TotalSeconds != 300 {
		t.Fatalf("seeded plan: %+v", sess.Plan)
	}

	body := fmt.Sprintf(`{"planVersionId":%d,"date":"2026-11-22","completed":true}`, sess.Plan.VersionID)
	resp, err := http.Post(srv.URL+"/api/people/jan/rounds", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var st struct {
		Streak    int  `json:"streak"`
		DoneToday bool `json:"doneToday"`
	}
	json.NewDecoder(resp.Body).Decode(&st)
	resp.Body.Close()
	if resp.StatusCode != 200 || st.Streak != 1 || !st.DoneToday {
		t.Fatalf("round: %d %+v", resp.StatusCode, st)
	}

	// A person added over the API gets the seeded plan in their language.
	req, _ := http.NewRequest("PUT", srv.URL+"/api/people/mariana", strings.NewReader(`{"name":"Mariana","language":"en","plan":"morgen-5"}`))
	req.Header.Set("Content-Type", "application/json")
	put, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	put.Body.Close()
	if put.StatusCode != 201 {
		t.Fatalf("add person: %d", put.StatusCode)
	}
	var m struct {
		Blocks []struct {
			Name string `json:"name"`
		} `json:"blocks"`
	}
	get(t, srv.URL+"/api/people/mariana/today", &m)
	if len(m.Blocks) != 5 || m.Blocks[0].Name != "Warm-up" {
		t.Fatalf("new person's plan: %+v", m)
	}

	// A plan read through the API and saved back unchanged is no new version;
	// a changed step is, and the page gets it at once.
	var detail struct {
		Version int             `json:"version"`
		Plan    json.RawMessage `json:"plan"`
	}
	get(t, srv.URL+"/api/plans/morgen-5", &detail)
	if detail.Version != 1 {
		t.Fatalf("seeded plan version: %d", detail.Version)
	}
	if code, saved := putJSON(t, srv.URL+"/api/plans/morgen-5", string(detail.Plan)); code != 200 || saved["changed"] != false || saved["version"] != 1.0 {
		t.Fatalf("saving the plan back unchanged: %d %v", code, saved)
	}
	longer := strings.Replace(string(detail.Plan), `"seconds":60`, `"seconds":90`, 1)
	if code, saved := putJSON(t, srv.URL+"/api/plans/morgen-5", longer); code != 200 || saved["changed"] != true || saved["version"] != 2.0 {
		t.Fatalf("saving a changed plan: %d %v", code, saved)
	}
	get(t, srv.URL+"/api/people/jan/today", &sess)
	if sess.Plan.TotalSeconds != 330 {
		t.Fatalf("after the change: %+v", sess.Plan)
	}

	page, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(page.Body)
	page.Body.Close()
	if !bytes.Contains(b, []byte("sunbox")) || bytes.Contains(b, []byte("googleapis")) {
		t.Fatal("the page must be served and load nothing from outside the home network")
	}
	manage, err := http.Get(srv.URL + "/verwalten.html")
	if err != nil {
		t.Fatal(err)
	}
	b, _ = io.ReadAll(manage.Body)
	manage.Body.Close()
	if manage.StatusCode != 200 || !bytes.Contains(b, []byte("mcp.js")) || bytes.Contains(b, []byte("https://")) {
		t.Fatalf("the manage page must be served and load nothing from outside: %d", manage.StatusCode)
	}
}

// TestEndToEndOverMCP runs the tools through the real app over Streamable HTTP,
// mixed with the REST API: both transports see the same data, and a plan read
// with one and saved with the other is not a new version.
func TestEndToEndOverMCP(t *testing.T) {
	ctx := context.Background()
	a, err := newApp(config{
		DBPath:   filepath.Join(t.TempDir(), "e2e.db"),
		TimeZone: "UTC",
		Stdout:   io.Discard,
		Stderr:   io.Discard,
		Now:      func() time.Time { return time.Date(2026, 11, 22, 6, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close() }()
	hs, err := a.handlers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(hs.web)
	defer srv.Close()

	cs, err := mcp.NewClient(&mcp.Implementation{Name: "e2e", Version: "0"}, nil).
		Connect(ctx, &mcp.StreamableClientTransport{Endpoint: srv.URL + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()
	call := func(tool string, args any, out any) {
		t.Helper()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		if res.IsError {
			t.Fatalf("%s: %s", tool, res.Content[0].(*mcp.TextContent).Text)
		}
		data, _ := json.Marshal(res.StructuredContent)
		if err := json.Unmarshal(data, out); err != nil {
			t.Fatal(err)
		}
	}

	var people struct {
		People []struct{ Key, Plan string } `json:"people"`
	}
	call("list_people", map[string]any{}, &people)
	if len(people.People) != 1 || people.People[0].Key != "jan" || people.People[0].Plan != "morgen-5" {
		t.Fatalf("seeded people: %+v", people)
	}

	var plan struct {
		Version int            `json:"version"`
		Plan    map[string]any `json:"plan"`
	}
	call("get_plan", map[string]any{"key": "morgen-5"}, &plan)
	var saved struct {
		Version int  `json:"version"`
		Changed bool `json:"changed"`
	}
	call("update_plan", map[string]any{"key": "morgen-5", "plan": plan.Plan}, &saved)
	if saved.Changed || saved.Version != 1 {
		t.Fatalf("saving the seeded plan back unchanged: %+v", saved)
	}
	// The same plan through REST is unchanged too: both transports map to the same content.
	var rest struct {
		Plan json.RawMessage `json:"plan"`
	}
	get(t, srv.URL+"/api/plans/morgen-5", &rest)
	if code, out := putJSON(t, srv.URL+"/api/plans/morgen-5", string(rest.Plan)); code != 200 || out["changed"] != false {
		t.Fatalf("REST save after MCP: %d %v", code, out)
	}
	blocks := plan.Plan["blocks"].([]any)
	blocks[1].(map[string]any)["steps"].([]any)[0].(map[string]any)["seconds"] = 90
	call("update_plan", map[string]any{"key": "morgen-5", "plan": plan.Plan}, &saved)
	if !saved.Changed || saved.Version != 2 {
		t.Fatalf("saving a changed plan: %+v", saved)
	}

	var today struct {
		Plan struct {
			VersionID    int64 `json:"versionId"`
			TotalSeconds int   `json:"totalSeconds"`
		} `json:"plan"`
	}
	call("today_plan", map[string]any{"person": "jan"}, &today)
	if today.Plan.TotalSeconds != 330 {
		t.Fatalf("today after the change: %+v", today.Plan)
	}
	var st struct {
		Streak    int  `json:"streak"`
		DoneToday bool `json:"doneToday"`
	}
	call("log_round", map[string]any{"person": "jan", "planVersionId": today.Plan.VersionID, "date": "2026-11-22", "completed": true}, &st)
	call("streak", map[string]any{"person": "jan"}, &st)
	if st.Streak != 1 || !st.DoneToday {
		t.Fatalf("streak after a round over MCP: %+v", st)
	}
	// ... and the REST API sees the round.
	var sess struct {
		Stats struct{ Streak int } `json:"stats"`
	}
	get(t, srv.URL+"/api/people/jan/today", &sess)
	if sess.Stats.Streak != 1 {
		t.Fatalf("REST after a round over MCP: %+v", sess)
	}
}

func putJSON(t *testing.T, url, body string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest("PUT", url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func get(t *testing.T, url string, v any) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("GET %s: %d %s", url, resp.StatusCode, b)
	}
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		t.Fatal(err)
	}
}

func TestImportAndBackupCommands(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "cli.db")
	plan := filepath.Join("..", "..", "seed", "plan-morgen-5.yaml")
	var out, errOut bytes.Buffer
	ctx := context.Background()

	if err := run(ctx, []string{"import", "-db", db, plan}, &out, &errOut); err != nil {
		t.Fatal(err, errOut.String())
	}
	if err := run(ctx, []string{"import", "-db", db, plan}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.Contains(got, "saved as version 1") || !strings.Contains(got, "unchanged (version 1)") {
		t.Fatalf("import output: %s", got)
	}
	target := filepath.Join(dir, "copy.db")
	if err := run(ctx, []string{"backup", "-db", db, target}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatal(err)
	}
	if err := run(ctx, []string{"nonsense"}, &out, &errOut); err != errUsage {
		t.Fatalf("unknown command: %v", err)
	}
}
