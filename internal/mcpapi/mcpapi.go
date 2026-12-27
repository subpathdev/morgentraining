// Package mcpapi serves the Model Context Protocol (MCP) transport of
// Morgentraining: task-shaped tools over Streamable HTTP, next to the REST API.
//
// The tools call the same training domain as the REST API. This package only
// maps between its own wire types (wire.go) and the domain; no rule lives
// here. The published contract is the tools/list result, checked in as
// api/mcp-tools.json and compared in the tests.
package mcpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/subpathdev/morgentraining/internal/training"
)

// Trainer is what the training tools need from the domain.
type Trainer interface {
	Today() training.Date
	Session(ctx context.Context, personKey string, day training.Date) (training.Session, error)
	RecordRound(ctx context.Context, personKey string, in training.RoundInput) (training.Stats, error)
	Stats(ctx context.Context, personKey string, day training.Date) (training.Stats, error)
}

// PeopleEditor is what the people tools need.
type PeopleEditor interface {
	Roster(ctx context.Context, day training.Date) ([]training.PersonPlan, error)
	// SavePerson adds or updates a person and reports whether they are new.
	SavePerson(ctx context.Context, p training.PersonImport) (created bool, err error)
}

// PlanEditor is what the plan tools need.
type PlanEditor interface {
	Plans(ctx context.Context) ([]training.PlanVersion, error)
	Plan(ctx context.Context, key string) (training.PlanVersion, error)
	ImportPlan(ctx context.Context, imp training.PlanImport) (training.PlanResult, error)
	Exercises(ctx context.Context) ([]training.Exercise, error)
}

// Domain is everything the tools need. *training.Service implements it.
type Domain interface {
	Trainer
	PeopleEditor
	PlanEditor
}

var _ Domain = (*training.Service)(nil)

// Options configure the handler. A plain config struct with no rule.
type Options struct {
	Version string       // reported as serverInfo.version; "dev" if empty
	Logger  *slog.Logger // nil discards logs
}

// maxBody limits one JSON-RPC message; a plan with all its exercises is a few KB.
const maxBody = 64 << 10

// New returns the Streamable HTTP handler for the MCP endpoint (mounted at /mcp).
// It answers with JSON instead of an event stream and rejects cross-origin
// browser requests.
func New(svc Domain, opts Options) (http.Handler, error) {
	if svc == nil {
		return nil, errors.New("mcpapi: a Domain is required")
	}
	log := opts.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	srv := newServer(svc, opts.Version, log)
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{
		JSONResponse: true,
		// No sessions: the SDK runs a session's tool calls with the context of
		// its first request, so a session would keep the identity of whoever
		// opened it. Without, every call is checked on its own.
		Stateless: true,
	})
	// Same-origin pages and non-browser clients only: a page on another origin
	// must not change plans through a family member's browser.
	return http.NewCrossOriginProtection().Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		h.ServeHTTP(w, r)
	})), nil
}

// instructions tell an MCP client (and the LLM behind it) how the tools fit together.
const instructions = `Morgentraining is a family morning-workout service. Each person follows a plan;
a plan is a list of blocks, each with timed steps that use exercises from a shared library.
Plans are versioned: saving changed content creates a new version, and rounds keep the version they used.
Typical flows: "how is my streak?" -> streak. "What do I train today?" -> today_plan.
"Make the wall sit 60 s" -> get_plan, change the steps' seconds, update_plan with the whole plan.
"Mariana should do the short plan" -> list_people, then update_person.
Texts are given per language code (de, en, ...). Where the service has a login, you see and change only your own person (list_people returns just that one); plans are shared.`

func newServer(svc Domain, version string, log *slog.Logger) *mcp.Server {
	if version == "" {
		version = "dev"
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: "morgentraining", Version: version}, &mcp.ServerOptions{
		Instructions: instructions,
	})
	t := &tools{svc: svc, log: log}
	t.register(srv)
	srv.AddReceivingMiddleware(logCalls(log))
	return srv
}

// logCalls logs every tool call with its name, duration and outcome, so the
// access log stays readable although every call is a POST to /mcp.
func logCalls(log *slog.Logger) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			start := time.Now()
			res, err := next(ctx, method, req)
			attrs := []any{"method", method, "ms", time.Since(start).Milliseconds()}
			if call, ok := req.(*mcp.CallToolRequest); ok {
				attrs = append(attrs, "tool", call.Params.Name)
				if r, ok := res.(*mcp.CallToolResult); ok && r.IsError {
					attrs = append(attrs, "toolError", true)
				}
			}
			if err != nil {
				attrs = append(attrs, "err", err.Error())
			}
			log.Info("mcp", attrs...)
			return res, err
		}
	}
}

// errInternal hides details from clients; they go to the log.
var errInternal = errors.New("internal error")

// inputError is a problem with the arguments found while mapping them, such as
// an unparsable date. Its message goes to the client like a domain error.
type inputError struct{ msg string }

func (e *inputError) Error() string { return "invalid input: " + e.msg }

func invalidInput(msg string) error { return &inputError{msg: msg} }

// toolError turns an error into what the client sees as the tool's error text.
// Rule violations, unknown keys and missing rights are the caller's to fix, so they keep their
// message; anything else is logged and reported as "internal error".
func (t *tools) toolError(tool string, err error) error {
	var in *inputError
	if errors.Is(err, training.ErrInvalid) || errors.Is(err, training.ErrNotFound) || errors.Is(err, training.ErrForbidden) || errors.As(err, &in) {
		return err
	}
	t.log.Error("mcp tool failed", "tool", tool, "err", err.Error())
	return errInternal
}
