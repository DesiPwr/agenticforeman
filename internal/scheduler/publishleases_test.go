package scheduler

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/pushcheck"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/ship"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// checkedShipper runs the real push check before each publish, as
// ship.Publisher does with its Check.
type checkedShipper struct {
	*fakeShipper
	check *pushcheck.Checker
}

func (c *checkedShipper) Publish(ctx context.Context, t ship.Ticket, w ship.Work) (github.PR, error) {
	if err := c.check.Check(ctx, t.Key, w.Dir, w.Branch); err != nil {
		return github.PR{}, err
	}
	return c.fakeShipper.Publish(ctx, t, w)
}

// branchChanging is a git repo whose branch afm/dev-1 changes files since
// main.
func branchChanging(t *testing.T, files ...string) string {
	t.Helper()
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-q", "-m", "base")
	gitIn(t, dir, "checkout", "-q", "-b", "afm/dev-1")
	for _, f := range files {
		p := filepath.Join(dir, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-q", "-m", "work")
	return dir
}

// firstPublish is DEV-1's first publish, its plan giving it web, which it
// leased as it started, its branch changing files changed and the real push
// check judging the push. surfaces are the run's other surfaces, each with
// the tickets the plan links to it.
func firstPublish(t *testing.T, changed []string, surfaces map[string]map[string]string) (*rig, *job) {
	t.Helper()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	s := r.scheduler(t, 2)
	r.surface(t, "web", map[string]string{"DEV-1": store.RelProduces})
	for name, links := range surfaces {
		r.surface(t, name, links)
	}
	for _, key := range []string{"DEV-1", "DEV-2"} {
		if _, err := r.store.GrantProducedLeases(ctx, r.runID, key); err != nil {
			t.Fatal(err)
		}
	}
	c, err := pushcheck.New(r.store, r.runID, "main", "")
	if err != nil {
		t.Fatal(err)
	}
	s.d.Pushes = c
	s.d.Shipper = &checkedShipper{fakeShipper: r.shipper, check: c}
	if err := r.store.SaveTicket(ctx, store.Ticket{RunID: r.runID, Key: "DEV-1", State: StateBuilding, Branch: "afm/dev-1"}); err != nil {
		t.Fatal(err)
	}
	dir := branchChanging(t, changed...)
	return r, &job{s: s, t: tracker.Ticket{Key: "DEV-1"}, sb: sandbox.Sandbox{Dir: dir, Branch: "afm/dev-1"}}
}

func hasLease(leases []store.Lease, surface string) bool {
	for _, l := range leases {
		if l.Surface == surface {
			return true
		}
	}
	return false
}

// A first publish changing a file in a free surface outside the
// ticket's plan, as reformatting a file the base carries unformatted does,
// leases it and publishes, with no stall and no person.
func TestAFirstPublishLeasesAFreeSurfaceOutsideItsPlan(t *testing.T) {
	t.Parallel()
	r, j := firstPublish(t, []string{"web/app.ts", "e2e/login.spec.ts"}, map[string]map[string]string{"e2e": nil})
	pr, err := j.publish(context.Background(), "the work")
	if err != nil {
		t.Fatalf("publish = %v, want it published", err)
	}
	if pr.Number == 0 {
		t.Fatal("publish opened no pull request")
	}
	if got := leasesOf(t, r, "DEV-1"); !hasLease(got, "e2e") {
		t.Errorf("DEV-1 leases = %+v, want one on e2e", got)
	}
	if w := r.ticket(t, "DEV-1").Waits; w != "" {
		t.Errorf("DEV-1 waits = %q, want none", w)
	}
	// The grant shows in the ticket's timeline, as a lease_granted event.
	events, err := r.store.ListSubjectEvents(context.Background(), r.runID, "e2e", store.EventLeaseGranted)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || !strings.Contains(events[0].Body, `"ticket":"DEV-1"`) || !strings.Contains(events[0].Body, `"by":"publish"`) {
		t.Errorf("lease events on e2e = %+v, want DEV-1's, granted for its push", events)
	}
}

// A first publish touching a surface another ticket holds waits, saying so
// on the ticket, and publishes once it is free.
func TestAFirstPublishWaitsForASurfaceAnotherTicketHolds(t *testing.T) {
	t.Parallel()
	r, j := firstPublish(t, []string{"web/app.ts", "e2e/login.spec.ts"},
		map[string]map[string]string{"e2e": {"DEV-2": store.RelProduces}})
	const why = "Publish waits: DEV-2 holds e2e"
	done := make(chan error, 1)
	go func() { _, err := j.publish(context.Background(), "the work"); done <- err }()
	waitFor(t, "DEV-1 to say its publish waits for e2e", func() bool { return r.ticket(t, "DEV-1").Waits == why })
	if _, ok := r.shipper.prOf("DEV-1"); ok {
		t.Fatal("DEV-1 published while DEV-2 holds e2e")
	}
	if _, err := r.store.ReleaseTicketLeases(context.Background(), r.runID, "DEV-2", "done"); err != nil {
		t.Fatal(err)
	}
	if err := awaitErr(t, done, "publish once DEV-2 released e2e"); err != nil {
		t.Fatalf("publish once e2e is free = %v", err)
	}
	if _, ok := r.shipper.prOf("DEV-1"); !ok {
		t.Error("DEV-1 did not publish once e2e was free")
	}
	if got := leasesOf(t, r, "DEV-1"); !hasLease(got, "e2e") {
		t.Errorf("DEV-1 leases = %+v, want one on e2e", got)
	}
	if got := leasesOf(t, r, "DEV-2"); len(got) != 0 {
		t.Errorf("DEV-2 leases = %+v once it released them, want none", got)
	}
	if w := r.ticket(t, "DEV-1").Waits; w != "" {
		t.Errorf("DEV-1 waits = %q once published, want none", w)
	}
}

// A push the check refuses for anything a publish does not lease itself,
// here a DB-owned surface only the DB agent grants, is still refused, which
// stalls the ticket.
func TestAFirstPublishTheCheckStillRefusesFails(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, j := firstPublish(t, []string{"web/app.ts", "db/001.sql"}, nil)
	if err := r.store.SaveSurface(ctx, store.Surface{RunID: r.runID, Name: "db", Paths: []string{"db/"}, Owner: "db"}); err != nil {
		t.Fatal(err)
	}
	_, err := j.publish(ctx, "the work")
	if !errors.Is(err, pushcheck.ErrUnleased) || !strings.Contains(err.Error(), "db/001.sql (surface db)") {
		t.Fatalf("publish = %v, want the push check's refusal for db", err)
	}
	if got := leasesOf(t, r, "DEV-1"); hasLease(got, "db") {
		t.Errorf("DEV-1 leases = %+v, want none on db", got)
	}
	if _, ok := r.shipper.prOf("DEV-1"); ok {
		t.Error("DEV-1 published past the push check")
	}
}
