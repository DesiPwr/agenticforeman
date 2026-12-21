package conductor

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// A worker that asks is handed the ticket with its brief and plan; once
// it pushed and reported done, the conductor checks the remote has that
// head and opens the pull request itself, recording every step.
func TestBuildOnAWorkerEndsInTheConductorsPullRequest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, online("ann", 2))
	done := f.build("ann")

	g := ask(t, f.desk, workerproto.WorkRequest{Machine: "ann", Slots: 1, Repos: []string{"acme/web"}})
	if g.Task != workerproto.TaskBuild || g.Run != f.run.ID || g.Ticket.Key != "DEV-7" || g.Brief != "Build DEV-7." ||
		g.Remote != f.remote || g.Plan.Branch != "afm/dev-7" || g.Plan.Base != "main" || g.Plan.Repo != "acme/web" ||
		!g.Gate.Here || len(g.Checks) != 1 || !slices.Equal(g.Ticket.Criteria, []string{"It lists them"}) {
		t.Fatalf("grant = %+v", g)
	}
	if m, ok := f.desk.Holds(ctx, "DEV-7"); !ok || m != "ann" {
		t.Errorf("Holds = %s, %v; want ann", m, ok)
	}
	if err := f.desk.Push(ctx, "ann", &workerproto.PushRequest{Lease: g.Lease, Ticket: "DEV-7", Branch: "afm/dev-7"}); err != nil {
		t.Fatalf("Push: %v", err)
	}
	if err := f.desk.Push(ctx, "ann", &workerproto.PushRequest{Lease: g.Lease, Ticket: "DEV-7", Branch: "main"}); err == nil {
		t.Error("a push to another branch was allowed")
	}
	head := pushBranch(t, f.remote)
	if err := f.desk.Event(ctx, "ann", &workerproto.EventReport{Lease: g.Lease, Ticket: "DEV-7", Event: EventPushed,
		Detail: `{"branch":"afm/dev-7","head":"` + head + `","turn":1}`}); err != nil {
		t.Fatalf("Event: %v", err)
	}
	if err := f.desk.Result(ctx, "ann", &workerproto.Result{Lease: g.Lease, Ticket: "DEV-7", Outcome: workerproto.OutcomeDone,
		Branch: "afm/dev-7", Head: head, Why: "It lists the widgets."}); err != nil {
		t.Fatalf("Result: %v", err)
	}
	b := wait(t, done)
	if b.err != nil || b.pr.Number != 41 || b.pr.Branch != "afm/dev-7" {
		t.Fatalf("Build = %+v, %v; want pull request 41 from afm/dev-7", b.pr, b.err)
	}
	if len(f.prs.opened) != 1 || f.prs.opened[0].Head != "afm/dev-7" || f.prs.opened[0].Base != "main" ||
		!strings.Contains(f.prs.opened[0].Body, "It lists the widgets.") || !strings.Contains(f.prs.opened[0].Body, "ann") {
		t.Errorf("opened = %+v", f.prs.opened)
	}
	want := []string{EventGranted, EventPushed, EventResult, EventPROpened}
	if got := f.kinds(t); !slices.Equal(got, want) {
		t.Errorf("events = %v; want %v", got, want)
	}
	if _, ok := f.desk.Holds(ctx, "DEV-7"); ok {
		t.Error("the worker still holds the ticket once its pull request is open")
	}
}

// A result whose head is not the remote branch's opens nothing.
func TestAResultTheRemoteDoesNotHoldOpensNoPullRequest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, online("ann", 1))
	done := f.build("ann")
	g := ask(t, f.desk, workerproto.WorkRequest{Machine: "ann", Slots: 1})
	pushBranch(t, f.remote)
	if err := f.desk.Result(ctx, "ann", &workerproto.Result{Lease: g.Lease, Ticket: "DEV-7", Outcome: workerproto.OutcomeDone,
		Branch: "afm/dev-7", Head: "0000000000000000000000000000000000000000"}); err != nil {
		t.Fatal(err)
	}
	if b := wait(t, done); b.err == nil || !strings.Contains(b.err.Error(), "remote") {
		t.Errorf("Build err = %v; want it to say the remote has another head", b.err)
	}
	if f.prs.count() != 0 {
		t.Errorf("%d pull requests opened; want none", f.prs.count())
	}
}

// A ticket has one holder. Once its lease is taken back and the ticket
// given to another machine, the first can no longer push, report, call
// the hub or read the ticket's events, and its result opens nothing.
func TestARevokedLeaseIsRefusedEverything(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, online("ann", 1), online("bob", 1))
	first := f.build("ann")
	g := ask(t, f.desk, workerproto.WorkRequest{Machine: "ann", Slots: 1})
	if err := f.desk.Revoke(ctx, g.Lease, "the machine went offline"); err != nil {
		t.Fatal(err)
	}
	if b := wait(t, first); !errors.Is(b.err, ErrLeaseRevoked) {
		t.Fatalf("Build err = %v; want ErrLeaseRevoked", b.err)
	}
	second := f.build("bob")
	g2 := ask(t, f.desk, workerproto.WorkRequest{Machine: "bob", Slots: 1})
	if g2.Lease == g.Lease {
		t.Fatal("bob was given ann's lease")
	}
	head := pushBranch(t, f.remote)
	for name, err := range map[string]error{
		"push":                 f.desk.Push(ctx, "ann", &workerproto.PushRequest{Lease: g.Lease, Ticket: "DEV-7", Branch: "afm/dev-7"}),
		"event":                f.desk.Event(ctx, "ann", &workerproto.EventReport{Lease: g.Lease, Ticket: "DEV-7", Event: EventPushed, Detail: `{}`}),
		"result":               f.desk.Result(ctx, "ann", &workerproto.Result{Lease: g.Lease, Ticket: "DEV-7", Outcome: "done", Branch: "afm/dev-7", Head: head}),
		"hub":                  hubErr(f.desk.Hub(ctx, "ann", &workerproto.HubCall{Lease: g.Lease, Role: "builder", Line: `{"jsonrpc":"2.0","id":1,"method":"ping"}`})),
		"events":               eventsErr(f.desk.LeaseEvents(ctx, "ann", g.Lease, 0)),
		"bob's lease from ann": f.desk.Push(ctx, "ann", &workerproto.PushRequest{Lease: g2.Lease, Ticket: "DEV-7", Branch: "afm/dev-7"}),
	} {
		if !errors.Is(err, ErrLeaseRevoked) || !errors.Is(err, api.ErrConflict) {
			t.Errorf("%s under a revoked lease: err = %v; want ErrLeaseRevoked as a conflict", name, err)
		}
	}
	if f.prs.count() != 0 {
		t.Errorf("%d pull requests opened from the revoked lease", f.prs.count())
	}
	if !slices.Contains(f.kinds(t), EventRefused) {
		t.Error("no worker_refused event records the refusals")
	}
	// bob, the holder now, carries on to the one pull request.
	if err := f.desk.Result(ctx, "bob", &workerproto.Result{Lease: g2.Lease, Ticket: "DEV-7", Outcome: "done", Branch: "afm/dev-7", Head: head}); err != nil {
		t.Fatal(err)
	}
	if b := wait(t, second); b.err != nil || f.prs.count() != 1 {
		t.Errorf("bob's build = %+v, %v with %d pull requests; want one", b.pr, b.err, f.prs.count())
	}
}

func hubErr(_ []byte, err error) error           { return err }
func eventsErr(_ []store.Event, err error) error { return err }

// A machine not approved for the run's repo, or not online, gets no work,
// counts no slots, and a build placed on it is refused saying why.
func TestOnlyOnlineEligibleMachinesGetWork(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	other := online("cat", 3)
	other.ReposAllowed = []string{"acme/api"}
	off := online("dan", 2)
	off.State = store.MachineOffline
	f := newFixture(t, online("ann", 2), other, off)
	slots, err := f.rw.Slots(ctx)
	if err != nil || len(slots) != 1 || slots["ann"] != 2 {
		t.Errorf("Slots = %v, %v; want ann's 2 alone", slots, err)
	}
	for _, m := range []string{"cat", "dan"} {
		if g, err := f.desk.Work(ctx, m, &workerproto.WorkRequest{Machine: m, Slots: 1}); g != nil || err != nil {
			t.Errorf("Work(%s) = %+v, %v; want none", m, g, err)
		}
		_, err := f.rw.Build(ctx, m, ticket)
		if err == nil {
			t.Errorf("Build on %s was not refused", m)
		}
	}
	_, err = f.rw.Build(ctx, "cat", ticket)
	if err == nil || !strings.Contains(err.Error(), "acme/web") {
		t.Errorf("Build on cat err = %v; want it to name the repo it is not approved for", err)
	}
	if !slices.Contains(f.kinds(t), EventRefused) {
		t.Error("the refusal is not on the ticket's record")
	}
}

// A review needing a connector the building worker lacks goes to a
// machine that has it: the lease passes to it with a review task, and
// the builder can no longer push.
func TestAReviewNeedingAConnectorGoesToAMachineWithIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, online("ann", 1), online("bob", 1))
	f.rw.run.ReviewConnectors = []string{"postgres-stage"}
	// bob said it has the connector when it last asked for work.
	if g, err := f.desk.Work(ctx, "bob", &workerproto.WorkRequest{Machine: "bob", Slots: 1, Connectors: []string{"postgres-stage"}}); g != nil || err != nil {
		t.Fatalf("bob's first ask = %+v, %v", g, err)
	}
	done := f.build("ann")
	g := ask(t, f.desk, workerproto.WorkRequest{Machine: "ann", Slots: 1})
	if g.Gate.Here {
		t.Error("ann was told to run the review it lacks the connector for")
	}
	head := pushBranch(t, f.remote)
	if err := f.desk.Result(ctx, "ann", &workerproto.Result{Lease: g.Lease, Ticket: "DEV-7", Outcome: "done", Branch: "afm/dev-7", Head: head}); err != nil {
		t.Fatal(err)
	}
	r := ask(t, f.desk, workerproto.WorkRequest{Machine: "bob", Slots: 1, Connectors: []string{"postgres-stage"}})
	if r.Task != workerproto.TaskReview || !r.Gate.Here || r.Plan.Branch != "afm/dev-7" || r.Lease == g.Lease ||
		!slices.Equal(r.Gate.Connectors, []string{"postgres-stage"}) {
		t.Fatalf("review grant = %+v", r)
	}
	if err := f.desk.Push(ctx, "ann", &workerproto.PushRequest{Lease: g.Lease, Ticket: "DEV-7", Branch: "afm/dev-7"}); !errors.Is(err, ErrLeaseRevoked) {
		t.Errorf("ann's push after the review moved: err = %v; want refused", err)
	}
	if err := f.desk.Result(ctx, "bob", &workerproto.Result{Lease: r.Lease, Ticket: "DEV-7", Outcome: "done", Branch: "afm/dev-7", Head: head}); err != nil {
		t.Fatal(err)
	}
	if b := wait(t, done); b.err != nil {
		t.Fatalf("Build: %v", b.err)
	}
	placed := f.events(t, EventReviewPlaced)
	if len(placed) != 1 || !strings.Contains(placed[0].Body, `"machine":"bob"`) || !strings.Contains(placed[0].Body, "ann lacks postgres-stage") {
		t.Errorf("review placed = %+v", placed)
	}
}

// A review whose gate did not pass on the other machine fails the build.
func TestAFailedReviewElsewhereOpensNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, online("ann", 1), online("bob", 1))
	f.rw.run.ReviewConnectors = []string{"pg"}
	_, _ = f.desk.Work(ctx, "bob", &workerproto.WorkRequest{Machine: "bob", Slots: 1, Connectors: []string{"pg"}})
	done := f.build("ann")
	g := ask(t, f.desk, workerproto.WorkRequest{Machine: "ann", Slots: 1})
	head := pushBranch(t, f.remote)
	_ = f.desk.Result(ctx, "ann", &workerproto.Result{Lease: g.Lease, Ticket: "DEV-7", Outcome: "done", Branch: "afm/dev-7", Head: head})
	r := ask(t, f.desk, workerproto.WorkRequest{Machine: "bob", Slots: 1, Connectors: []string{"pg"}})
	_ = f.desk.Result(ctx, "bob", &workerproto.Result{Lease: r.Lease, Ticket: "DEV-7", Outcome: workerproto.OutcomeStalled, Why: "the reviewer found a must-fix"})
	if b := wait(t, done); b.err == nil || !strings.Contains(b.err.Error(), "must-fix") {
		t.Errorf("Build err = %v; want the review's why", b.err)
	}
	if f.prs.count() != 0 {
		t.Error("a pull request opened after a failed review")
	}
}

// wantEventsRefused checks events the desk does not keep are refused as
// invalid under a live lease.
func wantEventsRefused(ctx context.Context, t *testing.T, f fixture, lease string) {
	t.Helper()
	for _, e := range []workerproto.EventReport{
		{Event: "plan_approved", Detail: `{}`},
		{Event: "agent_text", Session: "s9", Detail: `{"agent":"builder-DEV-8","ticket":"DEV-8","kind":"text","text":"x"}`},
		{Event: "agent_text", Session: "s9", Detail: `not json`},
	} {
		e.Lease, e.Ticket = lease, "DEV-7"
		if err := f.desk.Event(ctx, "ann", &e); !errors.Is(err, api.ErrInvalid) {
			t.Errorf("Event(%s %s): err = %v; want refused as invalid", e.Event, e.Detail, err)
		}
	}
}

// The worker's records land in the conductor's log as the conductor writes
// its own: agent events under the agent with their session, which is
// kept; check and findings events under the ticket. Anything else, or an
// agent of another ticket, is refused.
func TestWorkerEventsLandOnTheConductor(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, online("ann", 1))
	_ = f.build("ann")
	g := ask(t, f.desk, workerproto.WorkRequest{Machine: "ann", Slots: 1})
	ok := []workerproto.EventReport{
		{Event: "agent_session", Session: "s1", Detail: `{"agent":"builder-DEV-7","ticket":"DEV-7","kind":"session","session_id":"s1"}`},
		{Event: "agent_text", Session: "s1", Detail: `{"agent":"builder-DEV-7","ticket":"DEV-7","kind":"text","text":"working"}`},
		{Event: "check_finished", Detail: `{"request":3,"name":"make test","passed":true}`},
		// A worker's in-stack check waiting for room.
		{Event: "check_queued", Detail: `{"request":3,"name":"make lint","waiting":true}`},
		{Event: "review_findings", Detail: `{"round":0,"findings":[]}`},
	}
	for _, e := range ok {
		e.Lease, e.Ticket = g.Lease, "DEV-7"
		if err := f.desk.Event(ctx, "ann", &e); err != nil {
			t.Errorf("Event(%s): %v", e.Event, err)
		}
	}
	wantEventsRefused(ctx, t, f, g.Lease)
	if err := f.desk.Event(ctx, "ann", &workerproto.EventReport{Lease: g.Lease, Ticket: "DEV-8", Event: "check_finished", Detail: `{}`}); !errors.Is(err, ErrLeaseRevoked) {
		t.Errorf("an event for a ticket the lease is not for: err = %v; want refused", err)
	}
	texts := f.events(t, "agent_text")
	if len(texts) != 1 || texts[0].Subject != "builder-DEV-7" || texts[0].Session != "s1" {
		t.Errorf("agent_text = %+v", texts)
	}
	ss, err := f.st.TicketSessions(ctx, f.run.ID, "DEV-7")
	if err != nil || len(ss) != 1 || ss[0].ID != "s1" || ss[0].Role != "builder" {
		t.Errorf("sessions = %+v, %v; want the builder's s1", ss, err)
	}
	if got := f.events(t, "check_finished"); len(got) != 1 || got[0].Subject != "DEV-7" {
		t.Errorf("check_finished = %+v", got)
	}
	evs, err := f.desk.LeaseEvents(ctx, "ann", g.Lease, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		if e.Subject != "DEV-7" {
			t.Errorf("LeaseEvents gave %s's event %s", e.Subject, e.Kind)
		}
	}
}

func (f fixture) events(t *testing.T, kind string) []store.Event {
	t.Helper()
	evs, err := f.st.ListEvents(context.Background(), f.run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []store.Event
	for _, e := range evs {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}
