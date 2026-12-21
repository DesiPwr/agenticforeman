package scheduler

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A surface of documentation never keeps its producers from building at
// once. A code surface still does: TestConflictSetNeverBuildsTogether.
func TestDocsSurfaceDoesNotSerializeBuilds(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		surface plan.Surface
		want    int
	}{
		{"docs by paths", plan.Surface{Name: "docs.postman", Paths: []string{"docs/postman/**"}}, 2},
		{"docs by option", plan.Surface{Name: "api-spec", Paths: []string{"spec/openapi.yaml"}, Docs: true}, 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			p := plan.Derive([]plan.Surface{c.surface},
				[]plan.Ticket{{Key: "DEV-1", Produces: []string{c.surface.Name}}, {Key: "DEV-2", Produces: []string{c.surface.Name}}}, nil)
			if n := buildsAtOnce(t, []string{"DEV-1", "DEV-2"}, p); n != c.want {
				t.Errorf("%d built at once, want %d", n, c.want)
			}
		})
	}
}

// logged makes the scheduler log into a buffer it returns.
func logged(s *Scheduler) *bytes.Buffer {
	var buf bytes.Buffer
	s.log = slog.New(slog.NewTextHandler(&buf, nil))
	return &buf
}

// linkSurface saves a surface of the run, kept alone (not additive) as an
// older plan stored it, and the tickets' relations to it.
func (r *rig) linkSurface(t *testing.T, name string, paths []string, links map[string]string) {
	t.Helper()
	ctx := context.Background()
	if err := r.store.SaveSurface(ctx, store.Surface{RunID: r.runID, Name: name, Paths: paths}); err != nil {
		t.Fatal(err)
	}
	for ticket, rel := range links {
		if err := r.store.LinkTicketSurface(ctx, store.TicketSurface{RunID: r.runID, TicketKey: ticket, Surface: name, Relation: rel}); err != nil {
			t.Fatal(err)
		}
	}
}

// granted are the surfaces key holds a granted lease on.
func (r *rig) granted(t *testing.T, key string) []string {
	t.Helper()
	ls, err := r.store.ListLeases(context.Background(), r.runID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, l := range ls {
		if l.TicketKey == key && l.State == store.LeaseGranted {
			out = append(out, l.Surface)
		}
	}
	return out
}

// told is what the operator's inbox says, joined.
func (r *rig) told(t *testing.T) string {
	t.Helper()
	msgs, err := r.store.Inbox(context.Background(), r.runID, hub.Operator)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, m := range msgs {
		b.WriteString(m.Body + "\n")
	}
	return b.String()
}

// upShape is a case where XY-4067's pull request waits to merge
// after XY-4073, which writes the orbit.chargeback contract it uses, while
// XY-4067 still holds a lease on a surface XY-4073 produces.
func upShape(t *testing.T, shared string, paths []string) (*rig, *Scheduler, *loop) {
	t.Helper()
	ctx := context.Background()
	r := newRig(t, "XY-4067", "XY-4073")
	surfaces := []plan.Surface{{Name: "orbit.chargeback", Paths: []string{"internal/chargeback/**"}}, {Name: shared, Paths: paths}}
	p := plan.Derive(surfaces, []plan.Ticket{
		{Key: "XY-4067", Size: plan.SizeS, Consumes: []string{"orbit.chargeback"}, Produces: []string{shared}},
		{Key: "XY-4073", Size: plan.SizeM, Produces: []string{"orbit.chargeback", shared}},
	}, map[string]bool{"orbit.chargeback": true})
	s := r.planned(t, 2, p)
	r.linkSurface(t, shared, paths, map[string]string{"XY-4067": store.RelProduces, "XY-4073": store.RelProduces})
	if _, err := r.store.GrantProducedLeases(ctx, r.runID, "XY-4067"); err != nil {
		t.Fatal(err)
	}
	l := newLoop()
	l.known["XY-4067"], l.known["XY-4073"] = readyTicket("XY-4067"), readyTicket("XY-4073")
	l.waiting["XY-4067"] = waitingPR{pr: 7, t: readyTicket("XY-4067")}
	if s.grantProduced(ctx, l, "XY-4073") {
		t.Fatalf("XY-4073 granted %s while XY-4067 holds it; the shape needs the wait", shared)
	}
	return r, s, l
}

// XY-4067's open pull request only waits, so on the next poll it lets go of
// the Postman collection, and XY-4073 gets its lease.
func TestWaitingPullRequestReleasesItsDocsLease(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, s, l := upShape(t, "docs.postman", []string{"docs/postman/**"})

	s.polled(ctx, l)

	if got := r.granted(t, "XY-4067"); len(got) != 0 {
		t.Errorf("XY-4067 still holds %v while its pull request only waits", got)
	}
	if !s.grantProduced(ctx, l, "XY-4073") {
		t.Error("XY-4073 still waits for the Postman collection after one poll")
	}
}

// The same shape on a code surface is a cycle of waits: afm breaks it on
// one poll for the producer, logs it and tells the person.
func TestCycleOfWaitsIsBrokenForTheProducer(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, s, l := upShape(t, "orbit.ledger", []string{"internal/ledger/**"})
	l.waits["XY-4073"] = "waits for a surface it produces"
	logs := logged(s)

	s.polled(ctx, l)

	if !s.grantProduced(ctx, l, "XY-4073") {
		t.Fatal("XY-4073 still waits for orbit.ledger after one poll")
	}
	for _, want := range []string{"XY-4067 waits for XY-4073 to merge", "XY-4073 waits for XY-4067's lease on orbit.ledger", "XY-4073 gets the lease"} {
		if !strings.Contains(r.told(t), want) {
			t.Errorf("inbox says %q, want %q", r.told(t), want)
		}
		if !strings.Contains(logs.String(), want) {
			t.Errorf("log says %q, want %q", logs.String(), want)
		}
	}
	// Told once, however many polls see it.
	s.polled(ctx, l)
	if n := strings.Count(r.told(t), "circular wait"); n != 1 {
		t.Errorf("told of the cycle %d times, want once", n)
	}
}

// Two building tickets each waiting on the other's surface: the one ahead
// in build order gets the lease the other holds.
func TestCycleOfClaimsIsBrokenForTheTicketAheadInBuildOrder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	s := r.planned(t, 2, plan.Derive(nil, []plan.Ticket{{Key: "DEV-1", Size: plan.SizeS}, {Key: "DEV-2", Size: plan.SizeL}}, nil))
	r.linkSurface(t, "api", []string{"internal/api/**"}, map[string]string{"DEV-2": store.RelProduces})
	r.linkSurface(t, "db", []string{"internal/db/**"}, map[string]string{"DEV-1": store.RelProduces})
	for _, k := range []string{"DEV-1", "DEV-2"} {
		if _, err := r.store.GrantProducedLeases(ctx, r.runID, k); err != nil {
			t.Fatal(err)
		}
	}
	l := newLoop()
	l.claimWaits["DEV-1"] = &claimWait{t: readyTicket("DEV-1"), waits: []store.LeaseWait{r.claim(t, "DEV-1", "api", "DEV-2")}}
	l.claimWaits["DEV-2"] = &claimWait{t: readyTicket("DEV-2"), waits: []store.LeaseWait{r.claim(t, "DEV-2", "db", "DEV-1")}}

	s.polled(ctx, l)

	if got := r.granted(t, "DEV-2"); len(got) != 0 {
		t.Errorf("DEV-2 still holds %v; DEV-1, ahead in build order, should get it", got)
	}
	if got := r.granted(t, "DEV-1"); len(got) != 1 || got[0] != "db" {
		t.Errorf("DEV-1 holds %v, want its own db kept", got)
	}
	if _, held := s.grantClaims(ctx, l.claimWaits["DEV-1"]); len(held) != 0 {
		t.Errorf("DEV-1's claim still waits: %+v", held)
	}
}

// A paused builder waits for a lease a ticket not yet started holds, which
// waits for the paused one's conflict set: the paused builder has started,
// so it is nearer to merging and gets the lease.
func TestCycleThroughAConflictSetLetsTheStartedTicketGoOn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	p := plan.Derive([]plan.Surface{{Name: "core", Paths: []string{"internal/core/**"}, Design: true}},
		[]plan.Ticket{{Key: "DEV-1", Size: plan.SizeL, Produces: []string{"core"}}, {Key: "DEV-2", Size: plan.SizeS, Produces: []string{"core"}}}, nil)
	s := r.planned(t, 2, p)
	r.linkSurface(t, "api", []string{"internal/api/**"}, map[string]string{"DEV-2": store.RelProduces})
	if _, err := r.store.GrantProducedLeases(ctx, r.runID, "DEV-2"); err != nil {
		t.Fatal(err)
	}
	l := newLoop()
	l.claimWaits["DEV-1"] = &claimWait{t: readyTicket("DEV-1"), waits: []store.LeaseWait{r.claim(t, "DEV-1", "api", "DEV-2")}}
	l.waits["DEV-2"] = "waits for DEV-1: they share the surface core (a conflict set)"
	if !s.conflictsWithBuilding(l, "DEV-2") {
		t.Fatal("DEV-2 does not wait for DEV-1; the shape needs the wait")
	}

	s.polled(ctx, l)

	if got := r.granted(t, "DEV-2"); len(got) != 0 {
		t.Errorf("DEV-2 still holds %v after one poll; DEV-1 has started and should get it", got)
	}
	if !strings.Contains(r.told(t), "DEV-1 gets the lease: it has started building") {
		t.Errorf("inbox says %q, want DEV-1 given the way", r.told(t))
	}
}

// claim requests key's lease on surface and keeps it waiting for holder.
func (r *rig) claim(t *testing.T, key, surface, holder string) store.LeaseWait {
	t.Helper()
	ctx := context.Background()
	l, err := r.store.RequestLease(ctx, store.Lease{RunID: r.runID, Surface: surface, TicketKey: key})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.store.WaitLease(ctx, r.runID, l.ID, holder, "held"); err != nil {
		t.Fatal(err)
	}
	ws, err := r.store.WaitingLeases(ctx, r.runID)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range ws {
		if w.Request == l.ID {
			return w
		}
	}
	t.Fatalf("no waiting claim %d", l.ID)
	return store.LeaseWait{}
}

// The merge-line case: XY-4066's and XY-4073's open pull
// requests each wait to merge after the other, which writes the contract
// it uses. The cycle check sees the contract waits and tells the person,
// once, that the merge line lets the first green on the current base go
// first, rather than leaving it to them.
func TestCycleOfContractMergesIsToldWithTheMergeLinesWay(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "XY-4066", "XY-4073")
	p := plan.Derive(nil, []plan.Ticket{
		{Key: "XY-4066", Size: plan.SizeS, Produces: []string{"orbit.statement-module"}, Consumes: []string{"orbit.chargeback-module"}},
		{Key: "XY-4073", Size: plan.SizeM, Produces: []string{"orbit.chargeback-module"}, Consumes: []string{"orbit.statement-module"}},
	}, map[string]bool{"orbit.statement-module": true, "orbit.chargeback-module": true})
	s := r.planned(t, 2, p)
	logs := logged(s)
	l := newLoop()
	for _, k := range []string{"XY-4066", "XY-4073"} {
		l.known[k] = readyTicket(k)
		l.waiting[k] = waitingPR{pr: 7, t: readyTicket(k)}
	}

	s.polled(ctx, l)
	s.polled(ctx, l)

	told := r.told(t)
	for _, want := range []string{
		"XY-4066 waits for XY-4073 to merge: it uses the orbit.chargeback-module contract XY-4073 writes",
		"XY-4073 waits for XY-4066 to merge: it uses the orbit.statement-module contract XY-4066 writes",
		"a contract cycle: the merge line lets the first of them whose CI passes on the current base merge first, " +
			"the one earlier in build order when both do",
	} {
		if !strings.Contains(told, want) || !strings.Contains(logs.String(), want) {
			t.Errorf("inbox says %q and log %q, want %q", told, logs.String(), want)
		}
	}
	if strings.Contains(told, "which a person makes") || strings.Count(told, "circular wait") != 1 {
		t.Errorf("inbox says %q, want the contract cycle told once and not left to a person", told)
	}
}
