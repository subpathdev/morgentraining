package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/subpathdev/morgentraining/internal/auth"
	"github.com/subpathdev/morgentraining/internal/auth/fakeidp"
)

const janSub = "11111111-aaaa-4bbb-8ccc-000000000001"

// loginService is the service with login on, against a fake identity provider,
// on a database that already has Jan's history from before the login.
type loginService struct{ web, gateway, idp string }

// A secret makes it a confidential client; without one it is a public client.
func startLogin(t *testing.T, accounts string, secret ...string) loginService {
	t.Helper()
	ctx := context.Background()
	db := filepath.Join(t.TempDir(), "login.db")
	now := func() time.Time { return time.Date(2026, 11, 22, 6, 0, 0, 0, time.UTC) }
	cfg := config{DBPath: db, TimeZone: "UTC", Stdout: io.Discard, Stderr: io.Discard, Now: now}

	// Before the login: a round of the seeded person.
	before, err := newApp(cfg)
	if err != nil {
		t.Fatal(err)
	}
	hs, err := before.handlers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	old := httptest.NewServer(hs.web)
	var sess struct {
		Plan struct {
			VersionID int64 `json:"versionId"`
		} `json:"plan"`
	}
	get(t, old.URL+"/api/people/jan/today", &sess)
	body, _ := json.Marshal(map[string]any{"planVersionId": sess.Plan.VersionID, "date": "2026-11-22", "completed": true})
	resp, err := http.Post(old.URL+"/api/people/jan/rounds", "application/json", strings.NewReader(string(body)))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("round before the login: %v %v", resp, err)
	}
	_ = resp.Body.Close()
	old.Close()
	_ = before.Close()

	clientSecret := strings.Join(secret, "")
	idp := fakeidp.New("morgentraining", clientSecret,
		fakeidp.User{Sub: janSub, Name: "Jan", Groups: []string{"private"}},
		fakeidp.User{Sub: "sub-mariana", Name: "Mariana", Groups: []string{"private"}},
		fakeidp.User{Sub: "sub-work", Name: "Work", Groups: []string{"work"}})
	idpServer := httptest.NewServer(idp.Handler())
	t.Cleanup(idpServer.Close)
	idp.Issuer = idpServer.URL

	web := httptest.NewUnstartedServer(nil)
	cfg.Login = &auth.Config{Issuer: idp.Issuer, ClientID: "morgentraining", ClientSecret: clientSecret, PublicURL: "http://" + web.Listener.Addr().String(), Group: "private"}
	cfg.Accounts = accounts
	a, err := newApp(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	hs, err = a.handlers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	web.Config.Handler = hs.web
	web.Start()
	t.Cleanup(web.Close)
	gw := httptest.NewServer(hs.gateway)
	t.Cleanup(gw.Close)
	return loginService{web: web.URL, gateway: gw.URL, idp: idpServer.URL}
}

// signIn is a browser that signs in as sub; the status is that of the page it ends on.
func (s loginService) signIn(t *testing.T, sub string) (*http.Client, int) {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(s.idp)
	jar.SetCookies(u, []*http.Cookie{{Name: "fakeidp_user", Value: sub, Path: "/"}})
	c := &http.Client{Jar: jar}
	resp, err := c.Get(s.web + "/auth/login?return_to=/")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return c, resp.StatusCode
}

func do(t *testing.T, c *http.Client, method, url, body string, header ...string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestLoginKeepsTheHistoryAndLimitsToOneself(t *testing.T) {
	s := startLogin(t, "jan="+janSub)
	nobody := &http.Client{}
	for _, path := range []string{"/api/me", "/api/people", "/api/people/jan/today", "/api/plans"} {
		if code, _ := do(t, nobody, "GET", s.web+path, ""); code != http.StatusUnauthorized {
			t.Errorf("%s without a session: %d", path, code)
		}
	}
	if code, _ := do(t, nobody, "POST", s.web+"/mcp", "{}", auth.SubjectHeader, janSub); code != http.StatusUnauthorized {
		t.Errorf("the web port must not trust the gateway header: %d", code)
	}
	for _, path := range []string{"/", "/healthz"} {
		if code, _ := do(t, nobody, "GET", s.web+path, ""); code != http.StatusOK {
			t.Errorf("%s must be open: %d", path, code)
		}
	}

	jan, code := s.signIn(t, janSub)
	if code != http.StatusOK {
		t.Fatalf("sign in: %d", code)
	}
	if code, body := do(t, jan, "GET", s.web+"/api/me", ""); code != 200 || !strings.Contains(body, `"key":"jan"`) {
		t.Fatalf("me: %d %s", code, body)
	}
	if code, body := do(t, jan, "GET", s.web+"/api/people/jan/today", ""); code != 200 || !strings.Contains(body, `"totalDays":1`) {
		t.Fatalf("history from before the login: %d %s", code, body)
	}

	mariana, code := s.signIn(t, "sub-mariana")
	if code != http.StatusOK {
		t.Fatalf("a new account: %d", code)
	}
	if code, body := do(t, mariana, "GET", s.web+"/api/people", ""); code != 200 || strings.Contains(body, "jan") || !strings.Contains(body, "Mariana") {
		t.Fatalf("she sees only herself: %d %s", code, body)
	}
	if code, _ := do(t, mariana, "GET", s.web+"/api/people/jan/today", ""); code != http.StatusForbidden {
		t.Errorf("another person's day: %d", code)
	}
	if code, _ := do(t, mariana, "PUT", s.web+"/api/people/jan", `{"name":"x","language":"de","plan":"morgen-5"}`); code != http.StatusForbidden {
		t.Errorf("changing another person: %d", code)
	}
	if code, _ := do(t, jan, "PUT", s.web+"/api/people/jan", `{"name":"Jan","language":"en","plan":"morgen-5"}`, "Origin", "https://evil.example"); code != http.StatusForbidden {
		t.Errorf("a write from another site: %d", code)
	}

	if code, _ := do(t, jan, "POST", s.web+"/auth/logout", ""); code != http.StatusNoContent {
		t.Fatalf("logout: %d", code)
	}
	if code, _ := do(t, jan, "GET", s.web+"/api/me", ""); code != http.StatusUnauthorized {
		t.Errorf("after signing out: %d", code)
	}
}

func TestLoginRefusals(t *testing.T) {
	s := startLogin(t, "jan="+janSub)
	if _, code := s.signIn(t, "sub-work"); code != http.StatusForbidden {
		t.Errorf("an account outside the group: %d", code)
	}

	// Nobody linked yet: a new account must not become a second Jan.
	unlinked := startLogin(t, "")
	c, code := unlinked.signIn(t, janSub)
	if code != http.StatusForbidden {
		t.Errorf("sign in with an unlinked person around: %d", code)
	}
	if code, _ := do(t, c, "GET", unlinked.web+"/api/me", ""); code != http.StatusUnauthorized {
		t.Errorf("no session for a refused account: %d", code)
	}
}

func TestLoginAsConfidentialClient(t *testing.T) {
	s := startLogin(t, "jan="+janSub, "test-client-secret")
	if _, code := s.signIn(t, janSub); code != http.StatusOK {
		t.Fatalf("sign in with a client secret: %d", code)
	}
}

type subject struct{ sub string }

func (s subject) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set(auth.SubjectHeader, s.sub)
	return http.DefaultTransport.RoundTrip(r)
}

func TestMCPThroughAGateway(t *testing.T) {
	s := startLogin(t, "jan="+janSub)
	call := func(sub, tool string, args map[string]any) (string, bool) {
		t.Helper()
		ctx := context.Background()
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "e2e", Version: "0"}, nil).Connect(ctx,
			&mcp.StreamableClientTransport{Endpoint: s.gateway + "/mcp", HTTPClient: &http.Client{Transport: subject{sub}}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = cs.Close() }()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		return res.Content[0].(*mcp.TextContent).Text, res.IsError
	}
	if text, isErr := call(janSub, "streak", map[string]any{"person": "jan"}); isErr || !strings.Contains(text, `"totalDays":1`) {
		t.Errorf("own streak: %v %s", isErr, text)
	}
	if text, isErr := call("sub-stranger", "streak", map[string]any{"person": "jan"}); !isErr || !strings.Contains(text, "sign in once") {
		t.Errorf("an account without a person: %v %s", isErr, text)
	}
	if text, isErr := call("sub-stranger", "list_plans", map[string]any{}); !isErr {
		t.Errorf("plans without a person: %s", text)
	}
	if code, _ := do(t, &http.Client{}, "POST", s.gateway+"/mcp", "{}"); code != http.StatusUnauthorized {
		t.Errorf("a gateway call without a subject: %d", code)
	}
}

func TestLinkingNeverReassigns(t *testing.T) {
	db := filepath.Join(t.TempDir(), "link.db")
	start := func(accounts string) error {
		a, err := newApp(config{DBPath: db, TimeZone: "UTC", Stdout: io.Discard, Stderr: io.Discard, Accounts: accounts})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = a.Close() }()
		_, err = a.handlers(context.Background())
		return err
	}
	if err := start("jan=" + janSub); err != nil {
		t.Fatal(err)
	}
	if err := start("jan=" + janSub); err != nil {
		t.Errorf("the same link again: %v", err)
	}
	for _, bad := range []string{"jan=somebody-else", "ghost=x", "jan", "jan="} {
		if err := start(bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}
