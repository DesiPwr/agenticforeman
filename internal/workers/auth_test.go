package workers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerjoin"
)

// nopBackend is a backend no call should reach: a machine's call is
// refused before routing, or its route is not built.
type nopBackend struct{ api.Backend }

// everyRoute reads every route the API server registers from its source,
// so a route added later is walked too.
func everyRoute(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "api", "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`"(GET|POST|PUT|DELETE|PATCH) (/[^" ]*)"`)
	seen := map[string]bool{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f) //nolint:gosec // G304: the repo's own source
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllStringSubmatch(string(src), -1) {
			seen[m[1]+" "+m[2]] = true
		}
	}
	for _, r := range api.WorkerRoutes {
		seen[r.Method+" "+r.Path] = true
	}
	// The page, its files and signing in come before any token or key, and
	// so do a joining machine's own calls: asking to join, the hello that
	// checks the conductor and reading the answer carry the link's code or
	// the request's id, never a machine's key (TestALinkIsUsedOnce and the
	// join tests cover them).
	for _, open := range []string{"GET /{$}", "GET /assets/", "GET /ui/sign-in", "POST /workers/join"} {
		delete(seen, open)
	}
	out := make([]string, 0, len(seen))
	for r := range seen {
		out = append(out, r)
	}
	slices.Sort(out)
	if len(out) < 100 {
		t.Fatalf("found only %d routes; the source scan is broken", len(out))
	}
	return out
}

var wildcard = regexp.MustCompile(`\{[^}]+\}`)

func pathOf(route, machine string) (string, string) {
	method, path, _ := strings.Cut(route, " ")
	path = strings.ReplaceAll(path, "{name}", machine)
	path = strings.ReplaceAll(path, "{$}", "")
	return method, wildcard.ReplaceAllString(path, "1")
}

func machineCall(t *testing.T, srv *httptest.Server, method, path, name, key string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), method, srv.URL+path, strings.NewReader("{}"))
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

func serverOf(t *testing.T, f fixture) *httptest.Server {
	t.Helper()
	s, err := api.NewServer(nopBackend{}, api.ServerConfig{Token: "operator-token", Workers: f.svc, Server: "main"})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return srv
}

// must fails the test on err.
func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// wantCall has machine box call method path with key, and wants code.
func wantCall(t *testing.T, srv *httptest.Server, method, path, key string, code int, what string) {
	t.Helper()
	if got := machineCall(t, srv, method, path, "box", key); got != code {
		t.Errorf("%s: %s %s = %d, want %d", what, method, path, got, code)
	}
}

// wantRefusal wants a refusal of who's call what recorded, its detail
// holding why, and when.
func wantRefusal(t *testing.T, f fixture, who, what, why string) {
	t.Helper()
	rs, err := f.svc.WorkerRefusals(context.Background())
	must(t, err)
	for _, r := range rs {
		if r.Who == who && r.What == what && strings.Contains(r.Detail, why) && !r.At.IsZero() {
			return
		}
	}
	t.Errorf("no refusal of %s's %s saying %q recorded in %+v", who, what, why, rs)
}

// unapproved has machines asked (waiting), declined and removed, each
// holding a key whose hash the store keeps, and returns that key.
func unapproved(t *testing.T, f fixture) string {
	t.Helper()
	ctx := context.Background()
	secret, err := workerjoin.NewSecret()
	must(t, err)
	for _, name := range []string{"asked", "declined", "removed"} {
		_, err := f.ask(t, f.link(t), name, fullOffer())
		must(t, err)
	}
	_, err = f.svc.DeclineWorker(ctx, "declined", api.WorkerDecline{By: "ann"})
	must(t, err)
	_, err = f.svc.ApproveWorker(ctx, "removed", api.WorkerApprove{By: "ann"})
	must(t, err)
	_, err = f.svc.RemoveWorker(ctx, "removed", api.WorkerRemove{By: "ann"})
	must(t, err)
	// Each holds a key the store would accept, were it approved.
	for _, name := range []string{"asked", "declined", "removed"} {
		m, err := f.st.MachineByName(ctx, name)
		must(t, err)
		m.KeyHash = workerjoin.HashSecret(secret)
		must(t, f.st.UpdateMachine(ctx, m))
	}
	return secret
}

// ownRoute says whether method path is one of machine box's own routes.
func ownRoute(method, path string) bool {
	if path == "/workers/me" && method == http.MethodGet {
		return true
	}
	// hub and push, and a lease's events below leases/, are the worker
	// loop's.
	for _, r := range []string{"hello", "heartbeat", "work", "events", "results", "messages", "figures", "resources", "hub", "hook", "push"} {
		if strings.HasSuffix(path, "/workers/box/"+r) {
			return true
		}
	}
	return strings.HasPrefix(path, "/workers/box/leases/")
}

// An unapproved machine is refused by every API route, even holding a key
// whose hash the conductor keeps, as are a declined, a removed and an
// unknown one.
func TestAnUnapprovedMachineIsRefusedByEveryRoute(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	srv := serverOf(t, f)
	secret := unapproved(t, f)
	routes := everyRoute(t)
	for _, name := range []string{"asked", "declined", "removed", "unknown"} {
		for _, route := range routes {
			method, path := pathOf(route, name)
			if got := machineCall(t, srv, method, path, name, secret); got != http.StatusUnauthorized {
				t.Errorf("%s machine: %s %s = %d, want 401", name, method, path, got)
			}
		}
	}
	refusals, err := f.svc.WorkerRefusals(ctx)
	if err != nil || len(refusals) < len(routes) {
		t.Fatalf("refused calls recorded: %d, %v", len(refusals), err)
	}
}

// An approved machine reaches its own routes alone; every other route is
// refused, and a machine serving none of this server's reaches only
// GET /workers/me. A removed machine's key is refused on its next call.
func TestAnApprovedMachineReachesOnlyItsOwnRoutes(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	srv := serverOf(t, f)
	secret := f.approved(t, "box")
	_, err := f.ask(t, f.link(t), "peer", fullOffer())
	must(t, err)
	for _, route := range everyRoute(t) {
		method, path := pathOf(route, "box")
		got := machineCall(t, srv, method, path, "box", secret)
		own := ownRoute(method, path)
		switch {
		case own && (got == http.StatusUnauthorized || got == http.StatusForbidden):
			t.Errorf("own route %s %s = %d, want it let through", method, path, got)
		case !own && got != http.StatusForbidden && got != http.StatusUnauthorized:
			t.Errorf("%s %s = %d, want it refused", method, path, got)
		}
	}
	// The routes the worker loop calls are its own too.
	for _, own := range []string{"/workers/box/hub", "/workers/box/hook", "/workers/box/push", "/workers/box/leases/l1/events"} {
		if got := machineCall(t, srv, http.MethodPost, own, "box", secret); got == http.StatusUnauthorized || got == http.StatusForbidden {
			t.Errorf("own route %s = %d, want it let through", own, got)
		}
	}
	wantCall(t, srv, http.MethodGet, "/workers/box/leases/", secret, http.StatusForbidden, "a lease route naming no lease")
	// Another machine's routes are not this one's.
	wantCall(t, srv, http.MethodPost, "/workers/peer/heartbeat", secret, http.StatusForbidden, "another machine's route")
	// A refusal with a good key is recorded too, with who, what and why.
	wantRefusal(t, f, "box", "POST /workers/peer/heartbeat", "only its own")
	wantCall(t, srv, http.MethodGet, "/workers/me", "wrong-key", http.StatusUnauthorized, "a wrong key")
	_, err = f.svc.ChangeWorker(ctx, "box", api.WorkerChange{Servers: &[]string{}, By: "ann"})
	must(t, err)
	wantCall(t, srv, http.MethodPost, "/workers/box/heartbeat", secret, http.StatusForbidden, "serving none, its own route")
	wantRefusal(t, f, "box", "POST /workers/box/heartbeat", "does not serve")
	before, err := f.svc.WorkerRefusals(ctx)
	must(t, err)
	wantCall(t, srv, http.MethodGet, "/workers/me", secret, http.StatusOK, "serving none")
	// A call let through is not a refusal.
	if after, err := f.svc.WorkerRefusals(ctx); err != nil || len(after) != len(before) {
		t.Errorf("a call let through was recorded as refused: %d refusals, then %d (%v)", len(before), len(after), err)
	}
	_, err = f.svc.RemoveWorker(ctx, "box", api.WorkerRemove{By: "ann"})
	must(t, err)
	wantCall(t, srv, http.MethodGet, "/workers/me", secret, http.StatusUnauthorized, "removed")
	if m, _ := f.st.MachineByName(ctx, "box"); m.State != store.MachineRemoved {
		t.Fatalf("state %s", m.State)
	}
}
