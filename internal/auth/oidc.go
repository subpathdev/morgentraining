package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/subpathdev/morgentraining/internal/training"
)

// Config is the OpenID Connect client of the web login. A plain config struct.
type Config struct {
	Issuer string // the identity provider, e.g. https://id.example
	// ClientID names the client. ClientSecret is empty for a public client,
	// where PKCE alone protects the code.
	ClientID, ClientSecret string
	PublicURL              string // where the page is reached; the callback is PublicURL/auth/callback
	Group                  string // only members may sign in
}

// Login is the web login and the sessions that follow.
type Login interface {
	// Handler serves /auth/login, /auth/callback and /auth/logout.
	Handler() http.Handler
	// Session is the middleware of everything that needs a login: it answers
	// 401 without a session and else adds the signed-in person.
	Session(next http.Handler) http.Handler
}

const (
	sessionLifetime = 30 * 24 * time.Hour
	loginTTL        = 10 * time.Minute
	sessionCookie   = "morgentraining_session"
	stateCookie     = "morgentraining_oauth"
	// signedOutCookie makes the next login ask for the passkey again after an
	// explicit sign-out, so a shared phone doesn't sign the same person in.
	signedOutCookie = "morgentraining_signed_out"
	maxPending      = 1000
)

// pending is a login that was started and not yet finished.
type pending struct {
	nonce, verifier, returnTo string
	expires                   time.Time
}

type login struct {
	cfg      Config
	dir      Directory
	sessions SessionStore
	now      func() time.Time
	log      *slog.Logger
	secure   bool

	mu       sync.Mutex
	provider *oidc.Provider // found on first use, so the service starts without the provider
	pend     map[string]pending
}

// NewLogin returns the login. It does not contact the provider yet.
func NewLogin(cfg Config, dir Directory, sessions SessionStore, now func() time.Time, log *slog.Logger) (Login, error) {
	u, err := url.Parse(cfg.PublicURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, fmt.Errorf("the public URL %q must be an http(s) URL", cfg.PublicURL)
	}
	if cfg.Issuer == "" || cfg.ClientID == "" || cfg.Group == "" {
		return nil, errors.New("the login needs an issuer, a client ID and a group")
	}
	cfg.PublicURL = strings.TrimRight(cfg.PublicURL, "/")
	return &login{cfg: cfg, dir: dir, sessions: sessions, now: now, log: log, secure: u.Scheme == "https", pend: map[string]pending{}}, nil
}

func (l *login) discover(ctx context.Context) (*oidc.Provider, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.provider == nil {
		p, err := oidc.NewProvider(context.WithoutCancel(ctx), l.cfg.Issuer)
		if err != nil {
			return nil, err
		}
		l.provider = p
	}
	return l.provider, nil
}

func (l *login) oauth(p *oidc.Provider) *oauth2.Config {
	return &oauth2.Config{
		ClientID: l.cfg.ClientID, ClientSecret: l.cfg.ClientSecret, Endpoint: p.Endpoint(),
		RedirectURL: l.cfg.PublicURL + "/auth/callback", Scopes: []string{oidc.ScopeOpenID, "profile", "groups"},
	}
}

func (l *login) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /auth/login", l.start)
	mux.HandleFunc("GET /auth/callback", l.callback)
	mux.Handle("POST /auth/logout", http.NewCrossOriginProtection().Handler(http.HandlerFunc(l.logout)))
	return mux
}

func (l *login) Session(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(sessionCookie)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "sign in first")
			return
		}
		a, err := l.sessions.Session(r.Context(), hashToken(c.Value), l.now())
		if errors.Is(err, ErrNoSession) {
			http.SetCookie(w, l.cookie(sessionCookie, "", -time.Second))
			writeError(w, http.StatusUnauthorized, "sign in first")
			return
		}
		if err != nil {
			l.log.Error("read the session", "err", err.Error())
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		identify(w, r, l.dir, l.log, a, next)
	})
}

func (l *login) start(w http.ResponseWriter, r *http.Request) {
	p, err := l.discover(r.Context())
	if err != nil {
		l.unreachable(w, err)
		return
	}
	state, err1 := random()
	nonce, err2 := random()
	if err := errors.Join(err1, err2); err != nil {
		l.log.Error("random", "err", err.Error())
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	verifier := oauth2.GenerateVerifier()
	now := l.now()
	l.mu.Lock()
	for k, v := range l.pend {
		if now.After(v.expires) {
			delete(l.pend, k)
		}
	}
	full := len(l.pend) >= maxPending
	if !full {
		l.pend[state] = pending{nonce: nonce, verifier: verifier, returnTo: safeReturn(r.URL.Query().Get("return_to")), expires: now.Add(loginTTL)}
	}
	l.mu.Unlock()
	if full {
		http.Error(w, "too many logins at once", http.StatusTooManyRequests)
		return
	}
	// The state is also bound to this browser, so a link made by somebody else
	// does not sign this browser into their account.
	http.SetCookie(w, l.cookie(stateCookie, state, loginTTL))
	opts := []oauth2.AuthCodeOption{oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)}
	if _, err := r.Cookie(signedOutCookie); err == nil {
		opts = append(opts, oauth2.SetAuthURLParam("prompt", "login"), oauth2.SetAuthURLParam("max_age", "0"))
	}
	http.Redirect(w, r, l.oauth(p).AuthCodeURL(state, opts...), http.StatusFound)
}

// claims are the parts of the ID token and userinfo the login reads.
type claims struct {
	Name     string   `json:"name"`
	Username string   `json:"preferred_username"`
	Groups   []string `json:"groups"`
}

func (l *login) callback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	state := q.Get("state")
	c, err := r.Cookie(stateCookie)
	l.mu.Lock()
	pend, known := l.pend[state]
	delete(l.pend, state)
	l.mu.Unlock()
	http.SetCookie(w, l.cookie(stateCookie, "", -time.Second))
	if err != nil || state == "" || c.Value != state || !known || l.now().After(pend.expires) {
		refuse(w, http.StatusBadRequest, "This login did not start here or is too old. Open the app and sign in again.")
		return
	}
	if e := q.Get("error"); e != "" {
		l.log.Info("the provider refused the login", "error", e)
		refuse(w, http.StatusForbidden, "The login was refused.")
		return
	}
	p, err := l.discover(r.Context())
	if err != nil {
		l.unreachable(w, err)
		return
	}
	failed := func(why string, err error) {
		l.log.Info(why, "err", fmt.Sprint(err))
		refuse(w, http.StatusBadRequest, "The login failed. Sign in again.")
	}
	tok, err := l.oauth(p).Exchange(r.Context(), q.Get("code"), oauth2.VerifierOption(pend.verifier))
	if err != nil {
		failed("the code exchange failed", err)
		return
	}
	raw, _ := tok.Extra("id_token").(string)
	idt, err := p.Verifier(&oidc.Config{ClientID: l.cfg.ClientID, Now: l.now}).Verify(r.Context(), raw)
	if err != nil || idt.Nonce != pend.nonce {
		failed("the ID token was refused", err)
		return
	}
	var cl claims
	if err := idt.Claims(&cl); err != nil {
		failed("the ID token has unreadable claims", err)
		return
	}
	// Some providers leave the groups out of the ID token: ask userinfo then.
	if cl.Groups == nil {
		if ui, err := p.UserInfo(r.Context(), oauth2.StaticTokenSource(tok)); err == nil && ui.Subject == idt.Subject {
			if err := ui.Claims(&cl); err != nil {
				failed("userinfo has unreadable claims", err)
				return
			}
		}
	}
	a, err := training.ParseAccount(idt.Subject)
	if err != nil {
		failed("the ID token has no subject", err)
		return
	}
	if !slices.Contains(cl.Groups, l.cfg.Group) {
		l.log.Info("sign-in refused: not in the group", "group", l.cfg.Group)
		refuse(w, http.StatusForbidden, "This account may not use Morgentraining: it is not in the group "+l.cfg.Group+".")
		return
	}
	name := cl.Name
	if name == "" {
		name = cl.Username
	}
	if _, err := l.dir.SignIn(r.Context(), a, name); err != nil {
		if errors.Is(err, training.ErrForbidden) {
			l.log.Warn("sign-in refused: the account is linked to nobody and there are unlinked people", "account", a.String())
			refuse(w, http.StatusForbidden, "This account is not linked to a person yet. The account ID is in the server's log.")
			return
		}
		l.log.Error("sign in", "err", err.Error())
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	token, err := random()
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	now := l.now()
	if err := l.sessions.SaveSession(r.Context(), hashToken(token), a, now, now.Add(sessionLifetime)); err != nil {
		l.log.Error("save session", "err", err.Error())
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	http.SetCookie(w, l.cookie(sessionCookie, token, sessionLifetime))
	http.SetCookie(w, l.cookie(signedOutCookie, "", -time.Second))
	http.Redirect(w, r, pend.returnTo, http.StatusFound)
}

func (l *login) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		if err := l.sessions.DeleteSession(r.Context(), hashToken(c.Value)); err != nil {
			l.log.Error("delete session", "err", err.Error())
		}
	}
	http.SetCookie(w, l.cookie(sessionCookie, "", -time.Second))
	http.SetCookie(w, l.cookie(signedOutCookie, "1", sessionLifetime))
	w.WriteHeader(http.StatusNoContent)
}

func (l *login) unreachable(w http.ResponseWriter, err error) {
	l.log.Error("the identity provider is not reachable", "err", err.Error())
	http.Error(w, "The login is not available right now. Try again later.", http.StatusBadGateway)
}

// cookie is not readable by scripts, only sent over HTTPS when the page is
// served that way, and not sent along with cross-site sub-requests (Lax still
// lets the redirect back from the login through).
func (l *login) cookie(name, value string, maxAge time.Duration) *http.Cookie {
	return &http.Cookie{
		Name: name, Value: value, Path: "/", HttpOnly: true, Secure: l.secure,
		SameSite: http.SameSiteLaxMode, MaxAge: int(maxAge.Seconds()),
	}
}

// safeReturn accepts only a path on this site.
func safeReturn(s string) string {
	if !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") || strings.ContainsAny(s, "\\\r\n\t") {
		return "/"
	}
	return s
}

func random() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func hashToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

func refuse(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, "<!doctype html><meta charset=utf-8><meta name=viewport content=\"width=device-width\"><title>Morgentraining</title><body style=\"font:1.1rem system-ui;max-width:30rem;margin:3rem auto;padding:0 1rem\"><p>%s</p><p><a href=\"/\">Back</a></p>", html.EscapeString(msg))
}
