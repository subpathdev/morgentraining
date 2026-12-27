// Package auth turns a web login or a gateway's word into the signed-in person
// of a request. It is the part of the HTTP and MCP transports that knows about
// identity; the domain only sees training.WithPerson.
//
// Two ways in:
//   - the web login (OpenID Connect, authorization code with PKCE) and its
//     session cookie, for the pages, the REST API and /mcp next to them;
//   - a gateway that has checked the caller's token and passes its subject in
//     a header, for the MCP port that only gateways can reach.
package auth

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/subpathdev/morgentraining/internal/training"
)

// SubjectHeader is the header in which a gateway passes the caller's subject
// (the name the other services behind the gateways use).
const SubjectHeader = "X-Authenticated-Subject"

// ErrNoSession means there is no valid session for a cookie.
var ErrNoSession = errors.New("no session")

// Directory says which person an account is. *training.Service implements it.
type Directory interface {
	PersonFor(ctx context.Context, a training.Account) (training.Person, error)
	SignIn(ctx context.Context, a training.Account, name string) (training.Person, error)
}

// SessionStore keeps the web logins. Only the hash of the cookie's token is stored.
type SessionStore interface {
	SaveSession(ctx context.Context, tokenHash string, a training.Account, now, expires time.Time) error
	// Session returns the account of a session that has not expired at now, or ErrNoSession.
	Session(ctx context.Context, tokenHash string, now time.Time) (training.Account, error)
	DeleteSession(ctx context.Context, tokenHash string) error
}

// Gateway trusts the subject a gateway puts into SubjectHeader. Serve it only
// where nothing but that gateway can connect: whoever can is any account.
//
// A call without a subject gets 401. A subject that is no person yet passes
// without one, so every tool answers with what to do.
func Gateway(dir Directory, log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, err := training.ParseAccount(r.Header.Get(SubjectHeader))
		if err != nil {
			writeError(w, http.StatusUnauthorized, "the call carries no account")
			return
		}
		identify(w, r, dir, log, a, next)
	})
}

func identify(w http.ResponseWriter, r *http.Request, dir Directory, log *slog.Logger, a training.Account, next http.Handler) {
	ctx := r.Context()
	p, err := dir.PersonFor(ctx, a)
	switch {
	case err == nil:
		ctx = training.WithPerson(ctx, p.Key)
	case !errors.Is(err, training.ErrNotFound):
		log.Error("find the person of an account", "err", err.Error())
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	next.ServeHTTP(w, r.WithContext(ctx))
}

// writeError answers with the API's error body.
func writeError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
