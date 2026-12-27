// Command morgentraining serves the morning workout page and keeps plans and rounds in SQLite.
//
//	morgentraining serve  [-addr :8080] [-db morgentraining.db]
//	morgentraining import [-db morgentraining.db] FILE.yaml...
//	morgentraining backup [-db morgentraining.db] TARGET.db
//
// Settings can also come from the environment: MT_ADDR, MT_DB and MT_TZ
// (the time zone that decides which day "today" is, default Europe/Berlin).
// serve also reads MT_MCP_ADDR, MT_ACCOUNTS and the login: MT_AUTH_MODE
// (none or oidc), MT_OIDC_ISSUER, MT_OIDC_CLIENT_ID, MT_OIDC_CLIENT_SECRET
// (empty for a public client), MT_OIDC_GROUP and MT_PUBLIC_URL.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	_ "time/tzdata" // the container image has no zoneinfo

	"github.com/subpathdev/morgentraining/internal/auth"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	if errors.Is(err, errUsage) {
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

var errUsage = errors.New("usage")

// run parses the command line and runs one command on an app.
func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: morgentraining serve|import|backup [flags] (see -h of each)")
		return errUsage
	}
	cmd, args := args[0], args[1:]
	fl := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fl.SetOutput(stderr)
	dbPath := fl.String("db", env("MT_DB", "morgentraining.db"), "SQLite file (MT_DB)")

	var command func(*app) error
	configure := func(*config) error { return nil } // only serve has more to read
	switch cmd {
	case "serve":
		addr := fl.String("addr", env("MT_ADDR", ":8080"), "listen address (MT_ADDR)")
		mcpAddr := fl.String("mcp-addr", env("MT_MCP_ADDR", ""), "second port with only /mcp, for gateways (MT_MCP_ADDR)")
		configure = func(c *config) error {
			c.MCPAddr, c.Accounts = *mcpAddr, os.Getenv("MT_ACCOUNTS")
			if c.MCPAddr == *addr {
				return errors.New("MT_ADDR and MT_MCP_ADDR must differ")
			}
			var err error
			c.Login, err = loginConfig(os.Getenv)
			return err
		}
		command = func(a *app) error { return a.serve(ctx, *addr) }
	case "import":
		command = func(a *app) error {
			if fl.NArg() == 0 {
				return errors.New("import: name at least one YAML file")
			}
			return a.importFiles(ctx, fl.Args())
		}
	case "backup":
		command = func(a *app) error {
			if fl.NArg() != 1 {
				return errors.New("backup: name one target file")
			}
			return a.backup(ctx, fl.Arg(0))
		}
	default:
		fmt.Fprintf(stderr, "unknown command %q\n", cmd)
		return errUsage
	}
	if err := fl.Parse(args); err != nil {
		return errUsage
	}
	cfg := config{
		DBPath:   *dbPath,
		TimeZone: env("MT_TZ", "Europe/Berlin"),
		Stdout:   stdout,
		Stderr:   stderr,
	}
	if err := configure(&cfg); err != nil {
		return err
	}
	a, err := newApp(cfg)
	if err != nil {
		return err
	}
	defer a.Close()
	return command(a)
}

// loginConfig reads the login from the environment; nil means no login.
func loginConfig(getenv func(string) string) (*auth.Config, error) {
	switch mode := getenv("MT_AUTH_MODE"); mode {
	case "", "none":
		return nil, nil
	case "oidc":
	default:
		return nil, fmt.Errorf("MT_AUTH_MODE %q must be oidc or none", mode)
	}
	group := getenv("MT_OIDC_GROUP")
	if group == "" {
		group = "private"
	}
	c := &auth.Config{
		Issuer: getenv("MT_OIDC_ISSUER"), ClientID: getenv("MT_OIDC_CLIENT_ID"), ClientSecret: getenv("MT_OIDC_CLIENT_SECRET"),
		PublicURL: getenv("MT_PUBLIC_URL"), Group: group,
	}
	for name, v := range map[string]string{"MT_OIDC_ISSUER": c.Issuer, "MT_OIDC_CLIENT_ID": c.ClientID, "MT_PUBLIC_URL": c.PublicURL} {
		if v == "" {
			return nil, fmt.Errorf("%s is required with MT_AUTH_MODE=oidc", name)
		}
	}
	return c, nil
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
