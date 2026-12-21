package link

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// fakeInstall records the tags a keeper installs.
type fakeInstall struct {
	mu   sync.Mutex
	tags []string
	err  error
}

func (f *fakeInstall) update(_ context.Context, tag string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tags = append(f.tags, tag)
	return f.err
}

func (f *fakeInstall) installed() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.tags...)
}

func newKeeper(f *conductorFixture, afm string, busy *atomic.Int64, inst *fakeInstall, pack *Pack) *Keeper {
	d := NewDialer(f.worker, f.conductor.Fingerprint(), []string{f.addr}, DialerOptions{Timeout: 400 * time.Millisecond})
	return NewKeeper(KeeperOptions{
		Machine: "ann-mbp", Client: NewClient(d), Addresses: []string{"192.168.1.20:0"},
		AFMVersion: afm, Pack: pack, Busy: func() int { return int(busy.Load()) }, Update: inst.update,
	})
}

func TestAWorkerOnAnOlderVersionDrainsUpdatesAndRejoins(t *testing.T) {
	f := startConductor(t, store.MachineOnline)
	f.versions = Versions{AFM: "v1.2.0"}
	ctx := context.Background()
	var busy atomic.Int64
	busy.Store(1)
	inst := &fakeInstall{}
	k := newKeeper(f, "v1.1.0", &busy, inst, nil)

	// It holds a ticket: it takes no more and finishes that one first.
	if _, err := k.Once(ctx); err != nil {
		t.Fatal(err)
	}
	if ok, why := k.MayWork(); ok || !strings.Contains(why, "finishes the 1 ticket") || !strings.Contains(why, "v1.2.0") {
		t.Fatalf("while draining: may work %v, %q", ok, why)
	}
	if got := inst.installed(); len(got) != 0 {
		t.Fatalf("it updated while holding a ticket: %v", got)
	}

	// Its ticket done, it updates itself to the conductor's tag.
	busy.Store(0)
	if _, err := k.Once(ctx); err != nil {
		t.Fatal(err)
	}
	if got := inst.installed(); len(got) != 1 || got[0] != "v1.2.0" {
		t.Fatalf("installed %v, want the conductor's v1.2.0", got)
	}
	if ok, _ := k.MayWork(); ok {
		t.Fatal("it may work before it rejoins on the new version")
	}

	// The updated afm starts again and rejoins, with no operator.
	again := newKeeper(f, "v1.2.0", &busy, inst, nil)
	if _, err := again.Once(ctx); err != nil {
		t.Fatal(err)
	}
	if ok, why := again.MayWork(); !ok {
		t.Fatalf("after rejoining it may not work: %s", why)
	}
	m, err := f.st.MachineByName(ctx, "ann-mbp")
	if err != nil {
		t.Fatal(err)
	}
	if m.AFMVersion != "v1.2.0" {
		t.Errorf("the conductor records afm %s, want v1.2.0", m.AFMVersion)
	}
}

func TestAFailedUpdateIsSaidAndWorkStaysStopped(t *testing.T) {
	f := startConductor(t, store.MachineOnline)
	f.versions = Versions{AFM: "v1.2.0"}
	var busy atomic.Int64
	k := newKeeper(f, "v1.1.0", &busy, &fakeInstall{err: errors.New("CI has not passed")}, nil)
	if _, err := k.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	if ok, why := k.MayWork(); ok || !strings.Contains(why, "CI has not passed") {
		t.Fatalf("may work %v, %q; want stopped, saying why the update failed", ok, why)
	}
}

// packRemote is a pack repository with a render script, its bare remote
// and a worker's clone of it.
type packFixture struct {
	repo, remote, clone string
	first, second       string
}

func newPackFixture(t *testing.T) packFixture {
	t.Helper()
	render := "#!/bin/sh\nsed \"s/@KEY@/$PACK_KEY/\" pack.toml.in > pack.toml\n"
	repo := gitRepo(t, map[string]string{"pack.toml.in": "key = \"@KEY@\"\nversion = 1\n", "bin/render": render, ".gitignore": "pack.toml\n"})
	if err := os.Chmod(filepath.Join(repo, "bin", "render"), 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-q", "--allow-empty", "-m", "mode")
	p := packFixture{repo: repo, first: git(t, repo, "rev-parse", "HEAD")}
	p.remote = bareRemote(t, repo)
	p.clone = filepath.Join(t.TempDir(), "pack")
	git(t, repo, "clone", "-q", p.remote, p.clone)
	p.second = commitFiles(t, repo, map[string]string{"pack.toml.in": "key = \"@KEY@\"\nversion = 2\n"})
	git(t, repo, "push", "-q", p.remote, "main")
	return p
}

func TestAWorkerFetchesAndRendersTheConductorsPackWithItsOwnKeys(t *testing.T) {
	p := newPackFixture(t)
	t.Setenv("PACK_KEY", "owners-own-key")
	f := startConductor(t, store.MachineOnline)
	f.versions = Versions{AFM: "v1", Pack: p.second}
	ctx := context.Background()
	var busy atomic.Int64
	pack := &Pack{Dir: p.clone, Render: "bin/render"}
	k := newKeeper(f, "v1", &busy, &fakeInstall{}, pack)
	if _, err := k.Once(ctx); err != nil {
		t.Fatal(err)
	}
	if ok, why := k.MayWork(); !ok {
		t.Fatalf("after the pack update it may not work: %s", why)
	}
	if got := PackVersion(ctx, p.clone); got != p.second {
		t.Errorf("the worker's pack is at %s, want %s", got, p.second)
	}
	rendered, err := os.ReadFile(filepath.Join(p.clone, "pack.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rendered), "owners-own-key") || !strings.Contains(string(rendered), "version = 2") {
		t.Errorf("rendered pack %q, want version 2 with the owner's key", rendered)
	}
	m, err := f.st.MachineByName(ctx, "ann-mbp")
	if err != nil {
		t.Fatal(err)
	}
	if m.PackVersion != p.second {
		t.Errorf("the conductor records pack %s, want %s", m.PackVersion, p.second)
	}
}

func TestAPackItCannotUpdateLeavesTheWorkerWithoutWorkNamingTheVersion(t *testing.T) {
	p := newPackFixture(t)
	f := startConductor(t, store.MachineOnline)
	f.versions = Versions{AFM: "v1", Pack: "0123456789abcdef0123456789abcdef01234567"}
	var busy atomic.Int64
	k := newKeeper(f, "v1", &busy, &fakeInstall{}, &Pack{Dir: p.clone})
	if _, err := k.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	ok, why := k.MayWork()
	if ok || !strings.Contains(why, "0123456789abcdef") || !strings.Contains(why, "owner") {
		t.Fatalf("may work %v, %q; want stopped, naming the version for the owner", ok, why)
	}
	if got := PackVersion(context.Background(), p.clone); got != p.first {
		t.Errorf("a failed update moved the pack to %s", got)
	}
}

func TestAKeeperFindsTheConductorAgainWhenItMoves(t *testing.T) {
	f := startConductor(t, store.MachineOnline)
	ctx := context.Background()
	var busy atomic.Int64
	d := NewDialer(f.worker, f.conductor.Fingerprint(), []string{f.addr}, DialerOptions{Timeout: 400 * time.Millisecond})
	f.stop()
	moved, _ := f.listen(t)
	f.advertise(moved)
	b := beacon(t, f.conductor.Fingerprint(), func() []string { return []string{moved} })
	k := NewKeeper(KeeperOptions{
		Machine: "ann-mbp", Client: NewClient(d), AFMVersion: f.versions.AFM, Busy: func() int { return int(busy.Load()) },
		Beacons: func() []string { return []string{b} }, Pack: &Pack{Version: f.versions.Pack},
	})
	if _, err := k.Once(ctx); err != nil {
		t.Fatalf("the keeper did not find the moved conductor: %v", err)
	}
	if ok, why := k.MayWork(); !ok {
		t.Fatalf("may not work: %s", why)
	}
	if got := d.Current().Route.Addr; got != moved {
		t.Errorf("route %s, want %s", got, moved)
	}
}
