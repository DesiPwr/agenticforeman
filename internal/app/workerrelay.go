package app

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/link"
	"github.com/DesiPwr/agenticforeman/internal/worker"
)

// linkTo gives the builder's job its way to the conductor over the link d
// keeps, and its agents theirs: their hub and hooks are processes of their
// own, which hold no link key, so they reach the conductor through a relay
// on this machine. stop ends the relay.
func (w *workerBuilder) linkTo(ctx context.Context, o cli.WorkerConnectOptions, d *link.Dialer, home string,
	log *slog.Logger) (stop func(), err error) {
	afm, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("find afm itself, which starts each agent's hub: %w", err)
	}
	client := d.HTTPClient()
	relay, tokenFile, stop, err := startLinkRelay(ctx, client.Transport)
	if err != nil {
		return nil, err
	}
	w.cfg.Client = worker.NewClient("https://conductor", o.Name, linkCredential{}, client)
	w.cfg.Hub = networkHub(afm, relay, o.Name, tokenFile)
	w.cfg.Hooks = networkHooks(afm, relay, o.Name, os.Getenv, home, log)
	w.cfg.Pack = o.Pack
	if o.Pack != "" {
		if w.cfg.Pack, err = filepath.Abs(o.Pack); err != nil {
			stop()
			return nil, fmt.Errorf("find the pack: %w", err)
		}
	}
	return stop, nil
}

// linkCredential is a worker's on the link, where the machine's key is what
// the conductor checks and this header is not read.
type linkCredential struct{}

func (linkCredential) Authorization(context.Context) (string, error) { return "Bearer link", nil }

// startLinkRelay listens on loopback and forwards a machine's routes to the
// conductor through to, for callers holding the token in the file it
// writes, readable by this user alone.
func startLinkRelay(ctx context.Context, to http.RoundTripper) (base, tokenFile string, stop func(), err error) {
	dir, err := os.MkdirTemp("", "afm-relay-")
	if err != nil {
		return "", "", nil, fmt.Errorf("make the relay's folder: %w", err)
	}
	token, tokenFile := rand.Text(), filepath.Join(dir, "token")
	if err := os.WriteFile(tokenFile, []byte(token+"\n"), 0o600); err != nil {
		_ = os.RemoveAll(dir)
		return "", "", nil, fmt.Errorf("write the relay's token: %w", err)
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", "", nil, fmt.Errorf("listen for this machine's agents: %w", err)
	}
	srv := &http.Server{Handler: relayHandler(token, to), ReadHeaderTimeout: 30 * time.Second}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Default().Error("the relay for this machine's agents stopped", "err", err)
		}
	}()
	stop = func() {
		_ = srv.Close()
		_ = os.RemoveAll(dir)
	}
	return "http://" + ln.Addr().String(), tokenFile, stop, nil
}

func relayHandler(token string, to http.RoundTripper) http.Handler {
	conductor := &url.URL{Scheme: "https", Host: "conductor"}
	proxy := &httputil.ReverseProxy{Transport: to, Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(conductor)
		r.Out.Header.Del("Authorization")
	}}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := []byte(r.Header.Get("Authorization"))
		if subtle.ConstantTimeCompare(got, []byte("Bearer "+token)) != 1 || !strings.HasPrefix(r.URL.Path, "/workers/") {
			http.Error(w, "not this machine's agent", http.StatusForbidden)
			return
		}
		proxy.ServeHTTP(w, r)
	})
}
