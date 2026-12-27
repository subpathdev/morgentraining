package auth

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/subpathdev/morgentraining/internal/training"
)

func TestSafeReturn(t *testing.T) {
	for in, want := range map[string]string{
		"/":                      "/",
		"/verwalten.html?plan=a": "/verwalten.html?plan=a",
		"":                       "/",
		"https://evil.example":   "/",
		"//evil.example":         "/",
		"/\\evil.example":        "/",
		"/a\r\nSet-Cookie: x=1":  "/",
	} {
		if got := safeReturn(in); got != want {
			t.Errorf("safeReturn(%q) = %q, want %q", in, got, want)
		}
	}
}

// directory knows one person.
type directory struct{}

func (directory) PersonFor(_ context.Context, a training.Account) (training.Person, error) {
	if a.String() == "sub-jan" {
		return training.Person{Key: "jan"}, nil
	}
	return training.Person{}, training.ErrNotFound
}

func (d directory) SignIn(ctx context.Context, a training.Account, _ string) (training.Person, error) {
	return d.PersonFor(ctx, a)
}

func TestGateway(t *testing.T) {
	var person string
	h := Gateway(directory{}, slog.New(slog.NewTextHandler(io.Discard, nil)), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		person, _ = training.SignedInPerson(r.Context())
	}))
	for _, c := range []struct {
		sub    string
		status int
		person string
	}{
		{"sub-jan", 200, "jan"},
		{"sub-stranger", 200, ""},
		{"", 401, ""},
		{"two words", 401, ""},
	} {
		person = ""
		req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		req.Header.Set(SubjectHeader, c.sub)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != c.status || person != c.person {
			t.Errorf("subject %q: %d %q, want %d %q", c.sub, rec.Code, person, c.status, c.person)
		}
	}
}

// A callback nobody started here, for example a link somebody sent, is refused
// before the provider is asked anything.
func TestCallbackWithoutLoginIsRefused(t *testing.T) {
	l, err := NewLogin(Config{Issuer: "http://127.0.0.1:1", ClientID: "c", PublicURL: "https://morgen.example", Group: "private"},
		directory{}, nil, time.Now, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	for _, cookie := range []string{"", "forged"} {
		req := httptest.NewRequest(http.MethodGet, "/auth/callback?state=forged&code=x", nil)
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: stateCookie, Value: cookie})
		}
		rec := httptest.NewRecorder()
		l.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("cookie %q: %d", cookie, rec.Code)
		}
	}
}
