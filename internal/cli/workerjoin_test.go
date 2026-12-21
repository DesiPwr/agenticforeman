package cli

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	afmlink "github.com/DesiPwr/agenticforeman/internal/link"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerjoin"
	"github.com/DesiPwr/agenticforeman/internal/workers"
)

// tempKey is where a test's machine keeps its link key, never the
// operator's own ~/.afm.
func tempKey(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "worker.key")
}

// joinBackend is a backend no join call reaches.
type joinBackend struct{ api.Backend }

// conductor is a real conductor's API on a test address: its store, its
// workers service and its server.
type conductor struct {
	url   string
	svc   *workers.Service
	store *store.Store
}

func newConductor(t *testing.T) conductor {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	id, err := workerjoin.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	// The link names the address the server listens on, so it is taken
	// before the service is made.
	srv := httptest.NewUnstartedServer(nil)
	addr := "http://" + srv.Listener.Addr().String()
	svc, err := workers.New(workers.Config{Store: st, Identity: id, Server: "main", Version: "v1.0.0",
		Addresses: []string{addr},
		Repos:     func(context.Context) ([]string, error) { return []string{"acme/a", "acme/b"}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	s, err := api.NewServer(joinBackend{}, api.ServerConfig{Token: "op-token", Workers: svc, Server: "main"})
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = s.Handler()
	srv.Start()
	t.Cleanup(srv.Close)
	return conductor{url: addr, svc: svc, store: st}
}

// joinProber is a machine whose checks all pass unless told.
type joinProber struct{ dockerOff, noClaude bool }

func (p joinProber) ClaudeLogin(context.Context) error {
	if p.noClaude {
		return errors.New("not logged in")
	}
	return nil
}
func (joinProber) PlanUsage(context.Context) (float64, error)  { return 0.1, nil }
func (joinProber) GitHubLogin(context.Context) (string, error) { return "bob", nil }
func (joinProber) CanPush(_ context.Context, repo string) (bool, error) {
	return repo == "acme/a" || repo == "acme/b", nil
}
func (p joinProber) DockerMemoryMB(context.Context) (int, error) {
	if p.dockerOff {
		return 0, errors.New("Cannot connect to the Docker daemon")
	}
	return 8192, nil
}
func (joinProber) MemoryMB(context.Context) (int, error)        { return 32768, nil }
func (joinProber) CPUs() int                                    { return 8 }
func (joinProber) DiskFreeMB(context.Context) (int, error)      { return 100000, nil }
func (joinProber) Connectors(context.Context) ([]string, error) { return nil, nil }

func (c conductor) app(p joinProber) (App, *lockedBuffer, *lockedBuffer) {
	var out, errOut lockedBuffer
	return App{
		Version: "v1.0.0", Stdout: &out, Stderr: &errOut,
		JoinProber: func(string) workerjoin.Prober { return p },
		Connect: func(string) (*api.Client, error) {
			return api.NewClient(c.url, "op-token", nil) //nolint:wrapcheck // a test client
		},
		Getenv: func(k string) string {
			if k == "USER" {
				return "ann"
			}
			return ""
		},
	}, &out, &errOut
}

func (c conductor) link(t *testing.T) string {
	t.Helper()
	a, out, errOut := c.app(joinProber{})
	if code := a.Run(context.Background(), []string{"worker", "link", "--new"}); code != exitOK {
		t.Fatalf("afm worker link --new = %d: %s", code, errOut)
	}
	link, _, _ := strings.Cut(out.String(), "\n")
	if !strings.HasPrefix(link, workerjoin.LinkPrefix) {
		t.Fatalf("link --new printed %q", out)
	}
	return link
}

func TestJoinWaitsForApprovalAndKeepsTheKey(t *testing.T) {
	c := newConductor(t)
	link := c.link(t)
	home := t.TempDir()
	keyPath := filepath.Join(home, "link", "worker.key")
	a, out, errOut := c.app(joinProber{})
	done := make(chan int, 1)
	go func() {
		done <- a.Run(context.Background(), []string{"worker", "join", link, "--name", "box", "--home", home, "--key", keyPath, "--poll", "10ms", "--pings", "2"})
	}()
	ctx := context.Background()
	waitFor(t, func() bool { m, err := c.svc.Worker(ctx, "box"); return err == nil && m.State == store.MachineAsked })
	// The conductor keeps the machine under the key afm worker connect
	// links with, so the link lets it in once it is approved.
	linkKey, err := afmlink.LoadOrCreate(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := c.svc.Worker(ctx, "box"); m.Fingerprint != linkKey.Fingerprint() {
		t.Fatalf("kept under %s, its link key is %s", m.Fingerprint, linkKey.Fingerprint())
	}
	op, opOut, opErr := c.app(joinProber{})
	if code := op.Run(ctx, []string{"worker", "approve", "box", "--repos", "acme/a", "--slots", "1"}); code != exitOK {
		t.Fatalf("approve = %d: %s", code, opErr)
	}
	if !strings.Contains(opOut.String(), "Approved box") || !strings.Contains(opOut.String(), "repos acme/a") {
		t.Fatalf("approve printed %q", opOut)
	}
	select {
	case code := <-done:
		if code != exitOK {
			t.Fatalf("join = %d: %s %s", code, out, errOut)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("join did not see the approval")
	}
	if !strings.Contains(out.String(), "Approved by ann") {
		t.Fatalf("join printed %q", out)
	}
	cred := keptCredential(t, home, link)
	if code := callMe(t, c.url, "box", cred.Key); code != http.StatusOK {
		t.Fatalf("the kept key on GET /workers/me = %d", code)
	}
	c.listSetRemove(t)
	if code := callMe(t, c.url, "box", cred.Key); code != http.StatusUnauthorized {
		t.Fatalf("a removed machine's key on its next call = %d, want 401", code)
	}
}

// keptCredential is the credential afm worker join kept in home for link,
// which only its owner may read.
func keptCredential(t *testing.T, home, link string) WorkerCredential {
	t.Helper()
	path := WorkerCredentialFile(home, mustLink(t, link).Fingerprint)
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("credential file %v, %v", fi, err)
	}
	raw, _ := os.ReadFile(path) //nolint:gosec // the test's own file
	var cred WorkerCredential
	if err := json.Unmarshal(raw, &cred); err != nil || cred.Key == "" || cred.Machine != "box" {
		t.Fatalf("credential %s, %v", raw, err)
	}
	return cred
}

// listSetRemove has the operator's commands see approved machine box,
// change it, refuse to widen it, and remove it.
func (c conductor) listSetRemove(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	op, opOut, opErr := c.app(joinProber{})
	if code := op.Run(ctx, []string{"worker", "list"}); code != exitOK || !strings.Contains(opOut.String(), "box") ||
		!strings.Contains(opOut.String(), "approved") {
		t.Fatalf("list = %d %q %q", code, opOut, opErr)
	}
	op, opOut, opErr = c.app(joinProber{})
	if code := op.Run(ctx, []string{"worker", "set", "box", "--servers", "none"}); code != exitOK || !strings.Contains(opOut.String(), "servers none") {
		t.Fatalf("set = %d %q %q", code, opOut, opErr)
	}
	op, _, opErr = c.app(joinProber{})
	if code := op.Run(ctx, []string{"worker", "set", "box", "--slots", "9"}); code != exitFailed || !strings.Contains(opErr.String(), "offered") {
		t.Fatalf("set wider = %d %q", code, opErr)
	}
	op, opOut, opErr = c.app(joinProber{})
	if code := op.Run(ctx, []string{"worker", "remove", "box", "--why", "left"}); code != exitOK || !strings.Contains(opOut.String(), "Removed box") {
		t.Fatalf("remove = %d %q %q", code, opOut, opErr)
	}
}

func TestJoinSendsNothingWithAPieceMissing(t *testing.T) {
	cases := map[string]struct {
		p   joinProber
		fix string
	}{
		"Docker down":     {joinProber{dockerOff: true}, "Start Docker"},
		"no Claude login": {joinProber{noClaude: true}, "log in with /login"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c := newConductor(t)
			link := c.link(t)
			a, _, errOut := c.app(tc.p)
			code := a.Run(context.Background(), []string{"worker", "join", link, "--name", "box", "--home", t.TempDir(), "--key", tempKey(t), "--pings", "1"})
			if code != exitFailed || !strings.Contains(errOut.String(), "nothing was sent") || !strings.Contains(errOut.String(), tc.fix) {
				t.Fatalf("join = %d, %q", code, errOut)
			}
			if ms, _ := c.svc.Workers(context.Background()); len(ms) != 0 {
				t.Fatalf("a request reached the conductor: %+v", ms)
			}
			if l, _ := c.svc.JoinLink(context.Background()); l.State != api.LinkOn {
				t.Fatalf("the link was used: %s", l.State)
			}
		})
	}
}

func TestJoinRefusesAConductorWithAnotherFingerprint(t *testing.T) {
	c := newConductor(t)
	l := mustLink(t, c.link(t))
	other, err := workerjoin.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	l.Fingerprint = other.Fingerprint() // the address answers as another conductor than the link names
	a, _, errOut := c.app(joinProber{})
	code := a.Run(context.Background(), []string{"worker", "join", l.String(), "--name", "box", "--home", t.TempDir(), "--key", tempKey(t), "--pings", "1"})
	if code != exitFailed || !strings.Contains(errOut.String(), "fingerprint does not match") {
		t.Fatalf("join = %d, %q", code, errOut)
	}
	if ms, _ := c.svc.Workers(context.Background()); len(ms) != 0 {
		t.Fatalf("a request reached the conductor: %+v", ms)
	}
}

func TestJoinByAUsedLinkIsRefused(t *testing.T) {
	c := newConductor(t)
	link := c.link(t)
	a, _, errOut := c.app(joinProber{})
	if code := a.Run(context.Background(), []string{"worker", "join", link, "--name", "box", "--home", t.TempDir(), "--key", tempKey(t), "--no-wait", "--pings", "1"}); code != exitOK {
		t.Fatalf("first join = %d %q", code, errOut)
	}
	a, _, errOut = c.app(joinProber{})
	code := a.Run(context.Background(), []string{"worker", "join", link, "--name", "box2", "--home", t.TempDir(), "--key", tempKey(t), "--pings", "1"})
	if code != exitFailed || !strings.Contains(errOut.String(), "used already") {
		t.Fatalf("second join = %d %q", code, errOut)
	}
	op, opOut, _ := c.app(joinProber{})
	if code := op.Run(context.Background(), []string{"worker", "link"}); code != exitOK || !strings.Contains(opOut.String(), "was used by box") {
		t.Fatalf("link = %d %q", code, opOut)
	}
	op, opOut, _ = c.app(joinProber{})
	if code := op.Run(context.Background(), []string{"worker", "decline", "box", "--why", "not ours"}); code != exitOK || !strings.Contains(opOut.String(), "Declined box") {
		t.Fatalf("decline = %d %q", code, opOut)
	}
}

func mustLink(t *testing.T, s string) workerjoin.Link {
	t.Helper()
	l, err := workerjoin.ParseLink(s)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func callMe(t *testing.T, url, name, key string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url+"/workers/me", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+api.MachineToken(name, key))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	return res.StatusCode
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
