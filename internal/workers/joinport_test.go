package workers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerjoin"
)

// A conductor that does not listen for workers has no address another
// machine can reach, so it makes no join link and says how to listen.
func TestNoJoinLinkWithoutAnAddressForWorkers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "afm.db"))
	must(t, err)
	t.Cleanup(func() { _ = st.Close() })
	id, err := workerjoin.NewIdentity()
	must(t, err)
	svc, err := New(Config{Store: st, Identity: id, Server: "main"})
	must(t, err)
	_, err = svc.MakeJoinLink(ctx, "ann")
	if !errors.Is(err, api.ErrConflict) || !strings.Contains(err.Error(), "--workers-addr") {
		t.Fatalf("MakeJoinLink = %v, want a conflict naming --workers-addr", err)
	}
	if _, err := st.LatestJoinLink(ctx); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a link was kept anyway: %v", err)
	}
}

// The workers port serves a joining machine's calls and nothing else:
// no route that needs the operator's token or a machine's key is there.
func TestTheJoinHandlerServesOnlyJoining(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	s, err := api.NewServer(nopBackend{}, api.ServerConfig{Token: "operator-token", Workers: f.svc, Server: "main"})
	must(t, err)
	srv := httptest.NewServer(s.JoinHandler())
	t.Cleanup(srv.Close)

	c := workerjoin.Client{Addresses: []string{srv.URL}}
	if _, err := c.Hello(context.Background(), f.link(t), "nonce"); err != nil {
		t.Fatalf("hello on the join handler: %v", err)
	}
	for _, path := range []string{"/workers/me", "/workers", "/runs", "/workers/link", "/"} {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+path, nil)
		must(t, err)
		req.Header.Set("Authorization", "Bearer operator-token")
		res, err := http.DefaultClient.Do(req)
		must(t, err)
		_ = res.Body.Close()
		if res.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s on the join handler = %d, want 404", path, res.StatusCode)
		}
	}
}
