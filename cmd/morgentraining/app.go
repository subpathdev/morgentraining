package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"runtime/debug"
	"strings"
	"time"

	"github.com/subpathdev/morgentraining/internal/auth"
	"github.com/subpathdev/morgentraining/internal/httpapi"
	"github.com/subpathdev/morgentraining/internal/importer"
	"github.com/subpathdev/morgentraining/internal/mcpapi"
	"github.com/subpathdev/morgentraining/internal/sqlite"
	"github.com/subpathdev/morgentraining/internal/training"
	"github.com/subpathdev/morgentraining/seed"
	"github.com/subpathdev/morgentraining/web"
)

type config struct {
	DBPath   string
	TimeZone string
	Login    *auth.Config // nil: no login, anyone who reaches the service is anyone
	MCPAddr  string       // a second port with only /mcp, for gateways; "" for none
	// Accounts says which existing person is which account, as
	// "person=subject,person=subject". Applied at every start.
	Accounts string
	Stdout   io.Writer
	Stderr   io.Writer
	Now      func() time.Time // nil means time.Now
}

// app holds the wired-up parts. Each command is a method on it.
type app struct {
	cfg      config
	now      func() time.Time
	store    sqlite.DB
	svc      *training.Service
	importer *importer.Importer
	log      *slog.Logger
	stdout   io.Writer
}

func newApp(cfg config) (*app, error) {
	loc, err := time.LoadLocation(cfg.TimeZone)
	if err != nil {
		return nil, fmt.Errorf("time zone: %w", err)
	}
	store, err := sqlite.Open(cfg.DBPath)
	if err != nil {
		return nil, err
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	var opts []training.Option
	if cfg.Now != nil {
		opts = append(opts, training.WithClock(cfg.Now))
	}
	svc := training.NewService(store, loc, opts...)
	log := slog.New(slog.NewTextHandler(cfg.Stderr, nil))
	return &app{cfg: cfg, now: now, store: store, svc: svc, importer: importer.New(svc, log), log: log, stdout: cfg.Stdout}, nil
}

func (a *app) Close() error { return a.store.Close() }

// handlers are what the service serves.
type handlers struct {
	web     http.Handler // the page, REST API, health check and /mcp
	gateway http.Handler // /mcp and /healthz for gateways, on MCPAddr
}

// handlers seeds an empty database, links the configured accounts and returns
// the two HTTP handlers.
func (a *app) handlers(ctx context.Context) (handlers, error) {
	var none handlers
	if err := a.importer.SeedIfEmpty(ctx, seed.Files); err != nil {
		return none, err
	}
	if err := a.linkAccounts(ctx); err != nil {
		return none, err
	}
	// With login, the transports only reach the signed-in person.
	var cases training.UseCases = a.svc
	if a.cfg.Login != nil {
		cases = training.Restrict(a.svc)
	}
	rest, err := httpapi.New(cases, httpapi.Options{Static: web.Files, Logger: a.log})
	if err != nil {
		return none, err
	}
	mcp, err := mcpapi.New(cases, mcpapi.Options{Version: version(), Logger: a.log})
	if err != nil {
		return none, err
	}
	health := http.NewServeMux()
	health.Handle("/healthz", rest)
	root, gateway := http.NewServeMux(), health
	if a.cfg.Login == nil {
		a.log.Warn("no login: anyone who can reach the service can change people and plans")
		root.Handle("/mcp", mcp)
		root.Handle("/", rest)
		gateway.Handle("/mcp", mcp)
		return handlers{web: root, gateway: gateway}, nil
	}
	login, err := auth.NewLogin(*a.cfg.Login, a.svc, a.store, a.now, a.log)
	if err != nil {
		return none, err
	}
	// A page of another site must not write with a family member's cookie.
	sameOrigin := http.NewCrossOriginProtection()
	root.Handle("/auth/", login.Handler())
	root.Handle("/api/", sameOrigin.Handler(login.Session(rest)))
	root.Handle("/mcp", login.Session(mcp))
	root.Handle("/", rest)
	gateway.Handle("/mcp", auth.Gateway(a.svc, a.log, mcp))
	return handlers{web: root, gateway: gateway}, nil
}

// linkAccounts applies config.Accounts. It never reassigns: a conflict stops the start.
func (a *app) linkAccounts(ctx context.Context) error {
	for _, pair := range strings.Split(a.cfg.Accounts, ",") {
		if pair = strings.TrimSpace(pair); pair == "" {
			continue
		}
		key, sub, ok := strings.Cut(pair, "=")
		account, err := training.ParseAccount(sub)
		if !ok || err != nil {
			return fmt.Errorf("accounts: %q is not person=subject", pair)
		}
		if err := a.svc.Link(ctx, key, account); err != nil {
			return fmt.Errorf("link person %s: %w", key, err)
		}
		a.log.Info("account linked", "person", key)
	}
	return nil
}

// version is the module version the binary was built from, or "dev".
func version() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}

// serve runs the HTTP servers until ctx is cancelled, then shuts them down gracefully.
func (a *app) serve(ctx context.Context, addr string) error {
	h, err := a.handlers(ctx)
	if err != nil {
		return err
	}
	servers := []*http.Server{{Addr: addr, Handler: h.web, ReadHeaderTimeout: 5 * time.Second}}
	if a.cfg.MCPAddr != "" {
		servers = append(servers, &http.Server{Addr: a.cfg.MCPAddr, Handler: h.gateway, ReadHeaderTimeout: 5 * time.Second})
	}
	errc := make(chan error, len(servers))
	for _, srv := range servers {
		go func() { errc <- srv.ListenAndServe() }()
		a.log.Info("listening", "addr", srv.Addr)
	}

	running := len(servers)
	var failed error
	select {
	case err := <-errc:
		failed, running = err, running-1
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, srv := range servers {
		failed = errors.Join(failed, srv.Shutdown(shutdown))
	}
	for range running {
		if err := <-errc; !errors.Is(err, http.ErrServerClosed) {
			failed = errors.Join(failed, err)
		}
	}
	return failed
}

func (a *app) importFiles(ctx context.Context, names []string) error {
	for _, name := range names {
		data, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		res, err := a.importer.File(ctx, data)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		fmt.Fprintf(a.stdout, "%s: %s\n", name, res)
	}
	return nil
}

func (a *app) backup(ctx context.Context, target string) error {
	return a.store.Backup(ctx, target)
}
