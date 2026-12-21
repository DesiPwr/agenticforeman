package fleet_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/conductor"
	"github.com/DesiPwr/agenticforeman/internal/fleet"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// buildRig is the world's worker building through the fault proxy: its
// check-ins and builds, a bare remote with main, and a builder that
// commits one file, after release closes when one is given.
type buildRig struct {
	*world
	remote  string
	ci      *fleet.CheckIns
	builds  *fleet.Builds
	release chan struct{}
	sends   *sendWatch

	mu    sync.Mutex
	turns map[string]int // builder turns, by ticket
}

// turnsOf is how many builder turns ticket had on the worker.
func (r *buildRig) turnsOf(ticket string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.turns[ticket]
}

// waitLimit is the backstop on a build test waiting for something the
// worker or the conductor does: the test waits on the thing itself, and
// the backstop only turns a hang into a failure naming what never came.
// The tests run in parallel under the race detector on a loaded CI runner,
// so it is far above any real wait.
const waitLimit = 2 * time.Minute

// sendWatch is the worker's transport to the conductor, calling a hook
// as a message to one route sets out.
type sendWatch struct {
	next http.RoundTripper

	mu    sync.Mutex
	route string
	hook  func()
}

func (s *sendWatch) RoundTrip(req *http.Request) (*http.Response, error) {
	s.mu.Lock()
	var hook func()
	if s.hook != nil && strings.HasSuffix(req.URL.Path, "/"+s.route) {
		hook, s.hook = s.hook, nil
	}
	s.mu.Unlock()
	if hook != nil {
		hook()
	}
	return s.next.RoundTrip(req) //nolint:wrapcheck // a test transport
}

// cutAt cuts the link, a drop far shorter than the timeout, as the worker
// first sends to route: the link is partitioned before the message sets
// out, so it hangs; once the partition holds it, every connection is
// dropped, losing it, and the link comes back. Nothing waits a fixed time,
// so a loaded machine cannot move the cut off the message. The channel
// says, once the link is back, whether the cut caught the message.
func (r *buildRig) cutAt(route string) <-chan bool {
	sent, caught := make(chan struct{}), make(chan bool, 1)
	r.sends.mu.Lock()
	r.sends.route, r.sends.hook = route, func() { r.proxy.Partition(); close(sent) }
	r.sends.mu.Unlock()
	go func() {
		<-sent
		deadline := time.Now().Add(waitLimit)
		for r.proxy.Held() == 0 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		held := r.proxy.Held() > 0
		r.proxy.Drop()
		r.proxy.Restore()
		caught <- held
	}()
	return caught
}

// wasCut fails the test unless the cut caught its message.
func (r *buildRig) wasCut(caught <-chan bool, what string) {
	r.t.Helper()
	select {
	case ok := <-caught:
		if !ok {
			r.t.Errorf("the link was cut, but not with %s on it", what)
		}
	case <-time.After(waitLimit):
		r.t.Errorf("the worker never sent %s, so the link was never cut", what)
	}
}

// handDone waits for a hand to end with the worker's build done.
func (r *buildRig) handDone(out <-chan handed, ticket string) workerproto.Result {
	r.t.Helper()
	got := r.await(out, "the worker never finished "+ticket)
	if got.err != nil || got.res.Outcome != workerproto.OutcomeDone {
		r.t.Fatalf("hand of %s = %+v %v; want done", ticket, got.res, got.err)
	}
	return got.res
}

// await waits for a hand to end, failing as what only past waitLimit.
func (r *buildRig) await(out <-chan handed, what string) handed {
	r.t.Helper()
	select {
	case got := <-out:
		return got
	case <-time.After(waitLimit):
		r.t.Fatal(what)
	}
	return handed{}
}

func newBuildRig(t *testing.T, blocking bool) *buildRig {
	t.Helper()
	r := &buildRig{world: newWorld(t, nil), turns: map[string]int{}}
	r.sends = &sendWatch{next: r.client.HTTP.Transport}
	r.client.HTTP = &http.Client{Transport: r.sends}
	if blocking {
		r.release = make(chan struct{})
	}
	base := t.TempDir()
	r.remote = filepath.Join(base, "remote.git")
	gitIn(t, base, "init", "-q", "--bare", "-b", "main", r.remote)
	seed := filepath.Join(base, "seed")
	gitIn(t, base, "clone", "-q", r.remote, seed)
	commit(t, seed, "start")
	gitIn(t, seed, "push", "-q", "origin", "HEAD:main")
	var b *fleet.Builds
	r.ci = fleet.NewCheckIns(fleet.CheckInsConfig{
		// Check-ins time out on the test's clock, as the world's do: the rig
		// checks in only over a working link, which a loaded machine can
		// make slower than any real-time limit in CI.
		Machine: "ann-mbp", Conductor: r.client, Every: 300 * time.Millisecond, Now: r.clock.Now, Timeout: r.clock.Timeout,
		Leases: func() []string { return b.Leases() }, Busy: func() int { return b.Busy() },
		Drop: func(ctx context.Context, l workerproto.LeaseRevoked) { b.Drop(ctx, l) },
	})
	b = fleet.NewBuilds(fleet.BuildsConfig{
		Machine: "ann-mbp", Desk: r.client, Gate: r.ci, Slots: 1, Every: 20 * time.Millisecond,
		Prepare: func(_ context.Context, g workerproto.WorkGrant) (string, func(), error) {
			dir := filepath.Join(t.TempDir(), "wt")
			gitIn(t, base, "clone", "-q", r.remote, dir)
			// From the branch as last pushed, else its base, as the app's.
			start := "origin/" + g.Plan.Base
			if exec.CommandContext(r.ctx, "git", "-C", dir, "rev-parse", "--verify", "-q", "origin/"+g.Plan.Branch).Run() == nil {
				start = "origin/" + g.Plan.Branch
			}
			gitIn(t, dir, "checkout", "-q", "-B", g.Plan.Branch, start)
			return dir, func() {}, nil
		},
		Build: func(_ context.Context, dir string, g workerproto.WorkGrant) (string, error) {
			r.mu.Lock()
			r.turns[g.Ticket.Key]++
			r.mu.Unlock()
			if r.release != nil {
				<-r.release
			}
			if g.Ticket.Key == heldTicket {
				return "", fmt.Errorf("%w: its pushed commits are out of shape", fleet.ErrHeld)
			}
			return commit(t, dir, "built "+g.Ticket.Key+" on ann-mbp"), nil
		},
		// Stands in for the app's review gate: it records one finding and
		// passes unless the ticket is reviewFails.
		Review: func(ctx context.Context, dir string, g workerproto.WorkGrant, record func(context.Context, string, string)) (fleet.ReviewOutcome, error) {
			record(ctx, review.EventReviewFindings, `{"round":0,"findings":[{"file":"work.txt","summary":"reviewed on ann-mbp"}]}`)
			head := gitIn(t, dir, "rev-parse", "HEAD")
			if g.Ticket.Key == reviewFails {
				return fleet.ReviewOutcome{Head: head, Why: "the reviewer found a must-fix"}, nil
			}
			return fleet.ReviewOutcome{Head: head, Passed: true, Why: "reviewed on ann-mbp"}, nil
		},
		// Stands in for github.Push, which the app gives; it ignores the
		// build's end, so only the gate keeps a dropped build from pushing.
		Publish: func(ctx context.Context, dir, branch string) error {
			cmd := exec.CommandContext(context.WithoutCancel(ctx), "git", "push", "-q", "origin", "refs/heads/"+branch+":refs/heads/"+branch)
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				return errors.New(string(out))
			}
			return nil
		},
	})
	r.builds = b
	if err := r.ci.Once(r.ctx); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(r.ctx)
	t.Cleanup(cancel)
	go b.Run(ctx)
	return r
}

// hand hands ticket to ann-mbp at the desk, in the background.
func (r *buildRig) hand(ticket string) <-chan handed {
	out := make(chan handed, 1)
	g := workerproto.WorkGrant{Run: r.run, Ticket: workerproto.Ticket{Key: ticket, Title: "Widgets"},
		Plan: workerproto.PlanPart{Repo: "o/api", Base: "main", Branch: "afm/" + strings.ToLower(ticket)}}
	go func() {
		res, err := r.desk.Hand(r.ctx, "ann-mbp", g)
		out <- handed{res, err}
	}()
	return out
}

type handed struct {
	res workerproto.Result
	err error
}

// remoteHead is branch's commit on the remote, "" when it has none.
func (r *buildRig) remoteHead(branch string) string {
	out, err := exec.CommandContext(r.ctx, "git", "-C", r.remote, "rev-parse", "--verify", "-q", "refs/heads/"+branch).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func (r *buildRig) waitBusy(n int) {
	r.t.Helper()
	for deadline := time.Now().Add(waitLimit); r.builds.Busy() != n; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			r.t.Fatalf("the worker never had %d builds running; it has %d", n, r.builds.Busy())
		}
	}
}

// A ticket the conductor hands to a worker is built there: the worker
// asks for it, builds it, pushes its branch and sends its result, which
// ends the hand with the commit now on the remote.
func TestAWorkerBuildsATicketTheConductorHandsIt(t *testing.T) {
	t.Parallel()
	r := newBuildRig(t, false)
	res := r.handDone(r.hand("DEV-8"), "DEV-8")
	if head := r.remoteHead("afm/dev-8"); head == "" || head != res.Head {
		t.Errorf("the remote branch is at %q; want the worker's head %q", head, res.Head)
	}
	r.waitBusy(0)
}

// A worker cut off mid-build past the timeout has its ticket taken back:
// the conductor's hand ends at once so the ticket is placed again, and
// when the worker returns it is told to drop the ticket, pushes nothing
// for it once its builder finishes, and asks for new work.
func TestAWorkerCutOffMidBuildPushesNothingForTheTicketTakenBack(t *testing.T) {
	t.Parallel()
	r := newBuildRig(t, true)
	out := r.hand("DEV-9")
	r.waitBusy(1)
	lease := r.builds.Leases()[0]

	r.proxy.Partition()
	r.clock.Add(fleet.DefaultTimeout + 10*time.Second)
	r.sweep()
	if got := r.await(out, "the hand did not end when the ticket was taken back"); !errors.Is(got.err, conductor.ErrLeaseRevoked) {
		t.Fatalf("hand = %+v %v; want taken back", got.res, got.err)
	}
	r.proxy.Restore()
	if err := r.ci.Once(r.ctx); err != nil {
		t.Fatal(err)
	}
	close(r.release)
	r.waitBusy(0)
	if head := r.remoteHead("afm/dev-9"); head != "" {
		t.Errorf("the returning worker pushed %s for a ticket taken back", head)
	}
	if r.machine().State != store.MachineOnline || r.live(lease) {
		t.Errorf("the worker is %s and its lease live %v; want online with the lease ended", r.machine().State, r.live(lease))
	}
	// Back online with a free slot, it takes new work.
	r.handDone(r.hand("DEV-10"), "DEV-10, new work for the returning worker")
}

// The rig's worker checks in over a working link however slow it is, as a
// loaded CI runner makes it: only the test's clock times a call out, so
// the build tests never fail on the machine's speed.
func TestTheBuildRigChecksInOverASlowLink(t *testing.T) {
	t.Parallel()
	r := newBuildRig(t, false)
	r.proxy.SetDelay(time.Second)
	if err := r.ci.Once(r.ctx); err != nil {
		t.Fatalf("check-in over a slow link: %v", err)
	}
}

// A build that fails on the worker is reported as failed, so the
// conductor builds the ticket itself and the watch counts the failure.
func TestAFailedWorkerBuildIsReportedAsFailed(t *testing.T) {
	t.Parallel()
	r := newBuildRig(t, false)
	if err := os.WriteFile(filepath.Join(r.remote, "hooks", "pre-receive"), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := r.await(r.hand("DEV-11"), "the worker never reported DEV-11"); got.err != nil || got.res.Outcome != workerproto.OutcomeFailed || got.res.Why == "" {
		t.Errorf("hand = %+v %v; want failed, saying why", got.res, got.err)
	}
}

// heldTicket is the ticket the rig's builder stops for a person.
const heldTicket = "DEV-482"

// A build that stops for a person is reported as held, not failed, so the
// conductor holds the ticket rather than build it again, and nothing is
// pushed.
func TestAWorkerBuildHeldForAPersonIsReportedAsHeld(t *testing.T) {
	t.Parallel()
	r := newBuildRig(t, false)
	got := r.await(r.hand(heldTicket), "the worker never reported "+heldTicket)
	if got.err != nil || got.res.Outcome != workerproto.OutcomeHeld || !strings.Contains(got.res.Why, "out of shape") {
		t.Errorf("hand = %+v %v; want held, saying why", got.res, got.err)
	}
	if head := r.remoteHead("afm/dev-482"); head != "" {
		t.Errorf("the worker pushed %s for a ticket it held", head)
	}
}

// A drop shorter than the timeout as the worker asks to push changes
// nothing: it asks again once the link is back, pushes, and the build
// ends done, its work kept.
func TestADropAsTheWorkerAsksToPushChangesNothing(t *testing.T) {
	t.Parallel()
	r := newBuildRig(t, true)
	out := r.hand("DEV-12")
	r.waitBusy(1)
	cut := r.cutAt("publish")
	close(r.release)
	res := r.handDone(out, "DEV-12")
	r.wasCut(cut, "the ask to push")
	if head := r.remoteHead("afm/dev-12"); head == "" || head != res.Head {
		t.Errorf("the remote branch is at %q; want the worker's head %q", head, res.Head)
	}
}

// A drop shorter than the timeout as the worker sends its result changes
// nothing: it sends it again once the link is back, so the conductor
// hears the build done rather than taking the lease back to build it
// again.
func TestADropAsTheWorkerSendsItsResultChangesNothing(t *testing.T) {
	t.Parallel()
	r := newBuildRig(t, true)
	out := r.hand("DEV-13")
	r.waitBusy(1)
	cut := r.cutAt("results")
	close(r.release)
	res := r.handDone(out, "DEV-13")
	r.wasCut(cut, "the result")
	if head := r.remoteHead("afm/dev-13"); head == "" || head != res.Head {
		t.Errorf("the remote branch is at %q; want the worker's head %q", head, res.Head)
	}
}

// reviewFails is the ticket whose review the rig's gate does not pass.
const reviewFails = "DEV-485"

// handReview pushes ticket's branch, as an earlier build left it, and
// hands ann-mbp its review alone; it returns the branch's head.
func (r *buildRig) handReview(ticket string) (<-chan handed, string) {
	r.t.Helper()
	branch := "afm/" + strings.ToLower(ticket)
	dir := filepath.Join(r.t.TempDir(), "built")
	gitIn(r.t, filepath.Dir(dir), "clone", "-q", r.remote, dir)
	gitIn(r.t, dir, "checkout", "-q", "-b", branch)
	head := commit(r.t, dir, "built "+ticket+" earlier")
	gitIn(r.t, dir, "push", "-q", "origin", branch)
	g := workerproto.WorkGrant{Run: r.run, Task: workerproto.TaskReview, Ticket: workerproto.Ticket{Key: ticket, Title: "Widgets"},
		Plan: workerproto.PlanPart{Repo: "o/api", Base: "main", Branch: branch}, Gate: workerproto.GateSpec{Here: true}}
	out := make(chan handed, 1)
	go func() {
		res, err := r.desk.Hand(r.ctx, "ann-mbp", g)
		out <- handed{res, err}
	}()
	return out, head
}

// findingsOf are the review findings the conductor holds for ticket.
func (r *buildRig) findingsOf(ticket string) []store.Event {
	r.t.Helper()
	evs, err := r.st.ListSubjectEvents(r.ctx, r.run, ticket, review.EventReviewFindings)
	if err != nil {
		r.t.Fatal(err)
	}
	return evs
}

// a worker granted a review task runs the review gate on the
// ticket's branch as pushed, with no builder turn, pushes nothing, and
// reports the gate's findings and outcome to the conductor.
func TestAWorkerGrantedAReviewRunsTheGateAndNoBuilder(t *testing.T) {
	t.Parallel()
	r := newBuildRig(t, false)
	out, head := r.handReview("DEV-484")
	res := r.handDone(out, "DEV-484's review")
	if res.Head != head || r.remoteHead("afm/dev-484") != head {
		t.Errorf("reviewed head %q, remote at %q; want the branch as pushed, %q", res.Head, r.remoteHead("afm/dev-484"), head)
	}
	if n := r.turnsOf("DEV-484"); n != 0 {
		t.Errorf("the builder had %d turns; want none for a review", n)
	}
	if evs := r.findingsOf("DEV-484"); len(evs) != 1 || !strings.Contains(evs[0].Body, "reviewed on ann-mbp") {
		t.Errorf("review findings on the conductor = %+v; want the gate's one", evs)
	}
}

// a review the gate does not pass is reported stalled with why,
// its findings on the conductor, so the conductor opens no pull request.
func TestAWorkerReviewThatDoesNotPassIsReportedStalled(t *testing.T) {
	t.Parallel()
	r := newBuildRig(t, false)
	out, _ := r.handReview(reviewFails)
	got := r.await(out, "the worker never reported "+reviewFails)
	if got.err != nil || got.res.Outcome != workerproto.OutcomeStalled || !strings.Contains(got.res.Why, "must-fix") {
		t.Errorf("hand = %+v %v; want stalled, saying why", got.res, got.err)
	}
	if n := r.turnsOf(reviewFails); n != 0 {
		t.Errorf("the builder had %d turns; want none for a review", n)
	}
	if evs := r.findingsOf(reviewFails); len(evs) != 1 {
		t.Errorf("review findings on the conductor = %+v; want the gate's one", evs)
	}
}
