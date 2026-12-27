// Package fakeidp is a small OpenID Connect provider for tests (copied from
// subpathdev/shopping): discovery, authorization code with PKCE, ID tokens
// signed with a generated RSA key and userinfo. It has no passwords: the
// browser is whoever the cookie fakeidp_user names (default: the first user).
// Never use it outside tests.
package fakeidp

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// User is an account of the fake provider.
type User struct {
	Sub    string
	Name   string
	Groups []string
}

// Server is the provider. Set Issuer to the URL it is served at.
type Server struct {
	// Issuer is the URL the server is reached at, without a trailing slash.
	Issuer string
	// ClientID and ClientSecret are what a client must present; an empty
	// secret means a public client.
	ClientID     string
	ClientSecret string
	// GroupsInIDToken false leaves the groups out of the ID token, so the
	// client has to ask userinfo.
	GroupsInIDToken bool

	users []User
	key   *rsa.PrivateKey

	mu     sync.Mutex
	codes  map[string]grant
	tokens map[string]User // access token -> user, for userinfo
}

type grant struct {
	user                       User
	nonce, challenge, redirect string
	expires                    time.Time
}

// New returns a provider with the given users; the first is the default.
func New(clientID, clientSecret string, users ...User) *Server {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return &Server{ClientID: clientID, ClientSecret: clientSecret, GroupsInIDToken: true, users: users, key: key,
		codes: map[string]grant{}, tokens: map[string]User{}}
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (s *Server) sign(claims map[string]any) string {
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": "fake"})
	payload, _ := json.Marshal(claims)
	signing := b64(header) + "." + b64(payload)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, sum[:])
	if err != nil {
		panic(err)
	}
	return signing + "." + b64(sig)
}

func (s *Server) user(sub string) (User, bool) {
	for _, u := range s.users {
		if u.Sub == sub {
			return u, true
		}
	}
	return User{}, false
}

// Handler serves the provider.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", s.discovery)
	mux.HandleFunc("GET /jwks", s.jwks)
	mux.HandleFunc("GET /authorize", s.authorize)
	mux.HandleFunc("POST /token", s.token)
	mux.HandleFunc("GET /userinfo", s.userinfo)
	// For curl: choose who the browser is, and mint an MCP access token.
	mux.HandleFunc("GET /switch", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "fakeidp_user", Value: r.URL.Query().Get("user"), Path: "/"})
		_, _ = fmt.Fprintln(w, "ok")
	})
	return mux
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) discovery(w http.ResponseWriter, _ *http.Request) {
	doc := map[string]any{
		"issuer": s.Issuer, "authorization_endpoint": s.Issuer + "/authorize", "token_endpoint": s.Issuer + "/token",
		"jwks_uri": s.Issuer + "/jwks", "userinfo_endpoint": s.Issuer + "/userinfo",
		"response_types_supported": []string{"code"}, "subject_types_supported": []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"}, "code_challenge_methods_supported": []string{"S256"},
	}
	writeJSON(w, doc)
}

func (s *Server) jwks(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "alg": "RS256", "use": "sig", "kid": "fake",
		"n": b64(s.key.N.Bytes()), "e": b64(big.NewInt(int64(s.key.E)).Bytes()),
	}}})
}

func (s *Server) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("client_id") != s.ClientID || q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
		http.Error(w, "bad authorization request", http.StatusBadRequest)
		return
	}
	u := s.users[0]
	if c, err := r.Cookie("fakeidp_user"); err == nil {
		if found, ok := s.user(c.Value); ok {
			u = found
		}
	}
	code := b64(randomBytes(16))
	s.mu.Lock()
	s.codes[code] = grant{user: u, nonce: q.Get("nonce"), challenge: q.Get("code_challenge"), redirect: q.Get("redirect_uri"), expires: time.Now().Add(time.Minute)}
	s.mu.Unlock()
	back, err := url.Parse(q.Get("redirect_uri"))
	if err != nil {
		http.Error(w, "bad redirect", http.StatusBadRequest)
		return
	}
	v := back.Query()
	v.Set("code", code)
	v.Set("state", q.Get("state"))
	back.RawQuery = v.Encode()
	http.Redirect(w, r, back.String(), http.StatusFound)
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	id, secret, basic := r.BasicAuth()
	if !basic {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	if id != s.ClientID || secret != s.ClientSecret {
		http.Error(w, `{"error":"invalid_client"}`, http.StatusUnauthorized)
		return
	}
	s.mu.Lock()
	g, ok := s.codes[r.PostForm.Get("code")]
	delete(s.codes, r.PostForm.Get("code"))
	s.mu.Unlock()
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if !ok || time.Now().After(g.expires) || g.redirect != r.PostForm.Get("redirect_uri") || b64(sum[:]) != g.challenge {
		http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
		return
	}
	now := time.Now()
	claims := map[string]any{"iss": s.Issuer, "sub": g.user.Sub, "aud": s.ClientID, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix(), "nonce": g.nonce, "name": g.user.Name}
	if s.GroupsInIDToken {
		claims["groups"] = g.user.Groups
	}
	access := b64(randomBytes(16))
	s.mu.Lock()
	s.tokens[access] = g.user
	s.mu.Unlock()
	writeJSON(w, map[string]any{"access_token": access, "token_type": "Bearer", "expires_in": 3600, "id_token": s.sign(claims)})
}

func (s *Server) userinfo(w http.ResponseWriter, r *http.Request) {
	tok := r.Header.Get("Authorization")
	s.mu.Lock()
	u, ok := s.tokens[tok[min(len(tok), 7):]]
	s.mu.Unlock()
	if !ok {
		http.Error(w, "bad token", http.StatusUnauthorized)
		return
	}
	writeJSON(w, map[string]any{"sub": u.Sub, "name": u.Name, "groups": u.Groups})
}
