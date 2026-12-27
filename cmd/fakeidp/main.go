// Command fakeidp serves a fake OpenID Connect provider to try the login on
// your own machine. It asks for no password. Never run it anywhere else.
package main

import (
	"flag"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/subpathdev/morgentraining/internal/auth/fakeidp"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:9100", "listen address; http://<addr> is the issuer")
	flag.Parse()
	idp := fakeidp.New("morgentraining", "",
		fakeidp.User{Sub: "local-jan", Name: "Jan", Groups: []string{"private"}},
		fakeidp.User{Sub: "local-mariana", Name: "Mariana", Groups: []string{"private"}})
	idp.Issuer = "http://" + *addr
	slog.Info("fake identity provider", "issuer", idp.Issuer, "switch user", idp.Issuer+"/switch?user=local-mariana")
	srv := &http.Server{Addr: *addr, Handler: idp.Handler(), ReadHeaderTimeout: 5 * time.Second}
	if err := srv.ListenAndServe(); err != nil {
		slog.Error("serve", "err", err.Error())
		os.Exit(1)
	}
}
