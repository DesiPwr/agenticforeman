package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	afmlink "github.com/DesiPwr/agenticforeman/internal/link"
	"github.com/DesiPwr/agenticforeman/internal/workerjoin"
)

// The server's join side proves itself with a key kept beside its store,
// names the addresses machines join at in the link, and offers its projects' repos and its
// servers.
func TestNewWorkersOffersTheServersProjectsAndServers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	storePath := filepath.Join(t.TempDir(), "afm.db")
	b := newBackend(seededStore(t, storePath), backendConfig{})
	if _, err := b.CreateProject(ctx, api.Project{Name: "widgets", Options: api.RunOptions{GitHubRepo: "acme/widgets"}}); err != nil {
		t.Fatal(err)
	}
	links := func(context.Context) []api.ServerLink { return []api.ServerLink{{Name: "team"}} }
	joinAt := []string{"http://10.0.0.4:7443", "http://100.64.0.9:7443"}
	svc, err := newWorkers(b, cli.ServeOptions{Store: storePath, Addr: "127.0.0.1:7999", Version: "v1"}, joinAt, links, nil)
	if err != nil {
		t.Fatalf("newWorkers: %v", err)
	}
	if fi, err := os.Stat(identityFile(storePath)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("identity file: %v %v", fi, err)
	}
	l, err := svc.MakeJoinLink(ctx, "ann")
	if err != nil {
		t.Fatal(err)
	}
	link, err := workerjoin.ParseLink(l.Link)
	// The workers port at each address, never the loopback API.
	if err != nil || !slices.Equal(link.Addresses, joinAt) {
		t.Fatalf("link %+v, %v", link, err)
	}
	// One key: the join link names the key the link to workers
	// shows, so afm worker connect pins the conductor the machine joined.
	linkKey, err := afmlink.LoadOrCreate(identityFile(storePath))
	if err != nil {
		t.Fatal(err)
	}
	if linkKey.Fingerprint() != link.Fingerprint {
		t.Fatalf("the join link names %s, the link's key is %s", link.Fingerprint, linkKey.Fingerprint())
	}
	h, err := svc.JoinHello(ctx, workerjoin.HelloRequest{Code: link.Code, Nonce: "n"}, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(h.Repos, []string{"acme/widgets"}) || !slices.Equal(h.Servers, []string{unnamedServer, "team"}) {
		t.Fatalf("hello %+v", h)
	}
}
