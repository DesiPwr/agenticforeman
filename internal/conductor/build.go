package conductor

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/ship"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// Build builds t on machine: it leases the ticket to it, hands the grant
// over when the machine next asks for work, and waits for its result. The
// review gate runs there unless it lacks a connector the review needs,
// when the lease passes to a machine that has it. Once the remote branch
// holds the head reported, the conductor opens the pull request.
func (w *RunWorkers) Build(ctx context.Context, machine string, t tracker.Ticket) (github.PR, error) {
	return w.build(ctx, machine, t, nil)
}

// BuildOrdered is Build with t's work order: its grant carries the
// ticket's part of the approved plan and the brief the conductor's own
// builder would get, contracts included. The scheduler uses it.
func (w *RunWorkers) BuildOrdered(ctx context.Context, machine string, t tracker.Ticket, o scheduler.WorkOrder) (github.PR, error) {
	return w.of(o).build(ctx, machine, t, &o)
}

var _ scheduler.ReviewingWorkers = (*RunWorkers)(nil)

// Review has machine run t's review gate alone on its branch as pushed,
// with no builder, for a ticket whose next step is its review,
// and opens or keeps its pull request once the review passed.
func (w *RunWorkers) Review(ctx context.Context, machine string, t tracker.Ticket, o scheduler.WorkOrder) (github.PR, error) {
	return w.of(o).review(ctx, machine, t, o)
}

func (w *RunWorkers) review(ctx context.Context, machine string, t tracker.Ticket, o scheduler.WorkOrder) (pr github.PR, err error) {
	if w.run.Unavailable != "" {
		return github.PR{}, fmt.Errorf("review %s on %s: %s", t.Key, machine, w.run.Unavailable)
	}
	defer func() {
		if err != nil {
			w.endLease(ctx, t.Key, err)
		}
	}()
	m, err := w.d.st.MachineByName(ctx, machine)
	if err != nil {
		return github.PR{}, fmt.Errorf("review %s on %s: %w", t.Key, machine, err)
	}
	if ok, why := w.d.eligible(ctx, m, w.run); !ok {
		w.d.record(ctx, w.run.ID, t.Key, EventRefused, refusedBody{Machine: machine, What: "review", Why: why})
		return github.PR{}, fmt.Errorf("review %s on %s: %s", t.Key, machine, why)
	}
	g, err := w.grant(ctx, m, t, workerproto.TaskReview, hub.RoleReviewer, true, &o)
	if err != nil {
		return github.PR{}, err
	}
	res, err := w.await(ctx, machine, g)
	if err != nil {
		return github.PR{}, err
	}
	// No builder ran, so there is no report to record: res.Why is the
	// reviewer's.
	return w.publish(ctx, t, res, "", g)
}

func (w *RunWorkers) build(ctx context.Context, machine string, t tracker.Ticket, o *scheduler.WorkOrder) (pr github.PR, err error) {
	defer func() {
		if err != nil {
			w.endLease(ctx, t.Key, err)
		}
	}()
	return w.buildOn(ctx, machine, t, o)
}

// endLease takes back the run's live lease on key after its build failed,
// so the ticket can be leased again, a conductor-side rebuild's checks are
// answered, and no machine is said to hold it. It runs past ctx's end.
func (w *RunWorkers) endLease(ctx context.Context, key string, cause error) {
	ctx = context.WithoutCancel(ctx)
	l, err := w.d.st.LiveMachineLease(ctx, key)
	if err != nil || l.RunID != w.run.ID {
		return
	}
	if err := w.d.Revoke(ctx, l.ID, "the build ended without a pull request: "+cause.Error()); err != nil {
		w.d.cfg.Log.Warn("end a failed build's lease", "ticket", key, "err", err)
	}
}

func (w *RunWorkers) buildOn(ctx context.Context, machine string, t tracker.Ticket, o *scheduler.WorkOrder) (github.PR, error) {
	d := w.d
	if w.run.Unavailable != "" {
		d.record(ctx, w.run.ID, t.Key, EventRefused, refusedBody{Machine: machine, What: "build", Why: w.run.Unavailable})
		return github.PR{}, fmt.Errorf("%w: %s cannot be given %s: %s", scheduler.ErrWorkerRefused, machine, t.Key, w.run.Unavailable)
	}
	m, err := d.st.MachineByName(ctx, machine)
	if err != nil {
		return github.PR{}, fmt.Errorf("build %s on %s: %w", t.Key, machine, err)
	}
	if ok, why := d.eligible(ctx, m, w.run); !ok {
		d.record(ctx, w.run.ID, t.Key, EventRefused, refusedBody{Machine: machine, What: "build", Why: why})
		return github.PR{}, fmt.Errorf("%w: build %s on %s: %s", scheduler.ErrWorkerRefused, t.Key, machine, why)
	}
	review := w.placeReview(ctx, machine)
	g, err := w.grant(ctx, m, t, workerproto.TaskBuild, hub.RoleBuilder, review.Machine == machine, o)
	if err != nil {
		return github.PR{}, err
	}
	res, err := w.await(ctx, machine, g)
	if err != nil {
		return github.PR{}, err
	}
	// The builder's report, which a review elsewhere replaces in res.
	report := res.Why
	if review.Machine != machine {
		if res, err = w.reviewElsewhere(ctx, g, review, t, o); err != nil {
			return github.PR{}, err
		}
	}
	return w.publish(ctx, t, res, report, g)
}

// grant leases t to m and makes the grant of task for it, with its work
// order when the scheduler gave one.
func (w *RunWorkers) grant(ctx context.Context, m store.Machine, t tracker.Ticket, taskName, role string, gateHere bool,
	o *scheduler.WorkOrder) (workerproto.WorkGrant, error) {
	l, err := w.d.st.GrantMachineLease(ctx, store.MachineLease{RunID: w.run.ID, Ticket: t.Key, MachineID: m.ID})
	if err != nil {
		return workerproto.WorkGrant{}, fmt.Errorf("lease %s to %s: %w", t.Key, m.Name, err)
	}
	gate := w.run.Gate
	gate.Here, gate.Connectors = gateHere, w.run.ReviewConnectors
	if gate.Waivers, err = w.waivers(ctx, t.Key); err != nil {
		return workerproto.WorkGrant{}, err
	}
	o, g := w.withEarlier(ctx, t.Key, o), workerproto.WorkGrant{
		Lease: l.ID, Run: w.run.ID, Task: taskName, Role: role, Remote: w.run.Remote,
		Ticket: workerproto.Ticket{Key: t.Key, Title: t.Title, Criteria: tracker.CriteriaItems(t.Description)},
		Checks: w.run.Checks, Gate: gate, Stack: w.run.Stack, Hooks: w.run.Hooks, CommitTemplate: w.run.CommitTemplate,
		Builder: w.run.Builder,
	}
	g.Plan = w.planPart(t, o)
	if e := earlierOf(o); e != nil {
		g.Earlier = &workerproto.EarlierWork{Branch: g.Plan.Branch, PR: e.PR, URL: e.URL, MergeBase: e.MergeBase}
	}
	switch {
	case o != nil:
		g.Brief = o.Brief(t.Key, g.Plan.Branch, w.run.CommitShape)
	case w.run.Brief != nil:
		g.Brief = w.run.Brief(t)
	}
	w.d.record(ctx, w.run.ID, t.Key, EventGranted, grantedBody{Machine: m.Name, Lease: l.ID, Task: taskName,
		Why: fmt.Sprintf("%s asked for work and holds %s's lease to %s it", m.Name, t.Key, taskName)})
	return g, nil
}

// waivers are the review findings a person waived on key, for the gate a
// worker runs; nil when there are none, so the grant is as before.
func (w *RunWorkers) waivers(ctx context.Context, key string) ([]workerproto.Waiver, error) {
	ws, err := w.d.st.ReviewWaivers(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("grant %s: %w", key, err)
	}
	var out []workerproto.Waiver
	for _, x := range ws {
		out = append(out, workerproto.Waiver{File: x.File, Rule: x.Rule, Summary: x.Summary, Note: x.Note, By: x.By, Via: x.Via})
	}
	return out, nil
}

// planPart is t's part of the approved plan: its repo, base and branch,
// the run's checks it must pass, and from its work order the surfaces it
// produces and consumes and their paths.
func (w *RunWorkers) planPart(t tracker.Ticket, o *scheduler.WorkOrder) workerproto.PlanPart {
	p := workerproto.PlanPart{Repo: w.run.Repo, Base: w.run.Base, Branch: w.branch(t)}
	// Earlier work is built on where it was pushed.
	if e := earlierOf(o); e != nil && e.Branch != "" {
		p.Branch = e.Branch
	}
	for _, c := range w.run.Checks {
		p.Checks = append(p.Checks, c.Name)
	}
	if o != nil {
		p.Produces, p.Consumes, p.Surfaces = o.Produces, o.Consumes, o.Surfaces
	}
	return p
}

func (w *RunWorkers) branch(t tracker.Ticket) string {
	if w.run.Branch == nil {
		return "afm/" + strings.ToLower(t.Key)
	}
	return w.run.Branch(t)
}

// await hands g to machine and waits for a result that ended done.
func (w *RunWorkers) await(ctx context.Context, machine string, g workerproto.WorkGrant) (workerproto.Result, error) {
	res, err := w.d.handOver(ctx, machine, g)
	if errors.Is(err, ErrLeaseRevoked) && g.Task == workerproto.TaskBuild {
		// A build taken back from its machine is placed again, not
		// stalled. A review taken back is a branch already
		// built, which stalls as any failed review does.
		return res, fmt.Errorf("%w: %w", scheduler.ErrTakenBack, err)
	}
	if err != nil {
		return res, err
	}
	// A machine refusing to build, before building any of it, leaves the
	// ticket to the conductor. A refused review is a branch
	// already built, which stalls as any failed review does.
	if res.Outcome == workerproto.OutcomeRefused && g.Task == workerproto.TaskBuild {
		return res, fmt.Errorf("%w: %s refused to build %s: %s", scheduler.ErrWorkerRefused, machine, g.Ticket.Key, res.Why)
	}
	// A machine holding the ticket for a person is not a failed build: no
	// builder can fix it, here or elsewhere.
	if res.Outcome == workerproto.OutcomeHeld {
		return res, fmt.Errorf("%w: %s on %s: %s", scheduler.ErrHeldForPerson, g.Ticket.Key, machine, res.Why)
	}
	if res.Outcome != workerproto.OutcomeDone {
		return res, fmt.Errorf("%s of %s on %s ended %s: %s", g.Task, g.Ticket.Key, machine, res.Outcome, res.Why)
	}
	return res, nil
}

// placeReview is where the review gate of a ticket machine builds runs:
// machine itself unless a review connector it lacks is on another. With
// no machine able to, the builder runs it with what it has, and the
// gate's checks say what is missing.
func (w *RunWorkers) placeReview(ctx context.Context, builder string) scheduler.Place {
	cands := w.d.reviewCandidates(ctx, w.run)
	p, err := scheduler.PlaceReview(builder, w.run.ReviewConnectors, cands)
	if err != nil {
		return scheduler.Place{Machine: builder, Why: err.Error() + ", so " + builder + " reviews it with what it has"}
	}
	return p
}

// reviewCandidates are the online, eligible machines with the free slots
// and connectors they last asked for work with.
func (d *Desk) reviewCandidates(ctx context.Context, r Run) []scheduler.ReviewCandidate {
	ms, err := d.st.ListMachines(ctx)
	if err != nil {
		d.cfg.Log.Warn("read the machines to place a review", "err", err)
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []scheduler.ReviewCandidate
	for _, m := range ms {
		if ok, _ := d.eligible(ctx, m, r); !ok {
			continue
		}
		req := d.asked[m.Name]
		out = append(out, scheduler.ReviewCandidate{Machine: m.Name, FreeSlots: req.Slots, Connectors: req.Connectors})
	}
	return out
}

// reviewElsewhere passes the ticket's lease from the machine that built it
// to the one its review was placed on, and waits for the review.
func (w *RunWorkers) reviewElsewhere(ctx context.Context, built workerproto.WorkGrant, p scheduler.Place, t tracker.Ticket,
	o *scheduler.WorkOrder) (workerproto.Result, error) {
	w.d.record(ctx, w.run.ID, t.Key, EventReviewPlaced, placedBody{Machine: p.Machine, Why: p.Why})
	if err := w.d.Revoke(ctx, built.Lease, "built; its review runs on "+p.Machine); err != nil {
		return workerproto.Result{}, err
	}
	m, err := w.d.st.MachineByName(ctx, p.Machine)
	if err != nil {
		return workerproto.Result{}, fmt.Errorf("review %s on %s: %w", t.Key, p.Machine, err)
	}
	g, err := w.grant(ctx, m, t, workerproto.TaskReview, hub.RoleReviewer, true, o)
	if err != nil {
		return workerproto.Result{}, err
	}
	return w.await(ctx, p.Machine, g)
}

// PRReader reads a pull request. The *github.Client a desk opens pull
// requests with is one; without it a grant of earlier work names the pull
// request by number only.
type PRReader interface {
	Pull(ctx context.Context, number int) (github.Pull, error)
}

var _ PRReader = (*github.Client)(nil)

// earlierOf is o's earlier work, nil without a work order or earlier work.
func earlierOf(o *scheduler.WorkOrder) *scheduler.Earlier {
	if o == nil {
		return nil
	}
	return o.Earlier
}

// withEarlier is o with its earlier work's open pull request's address and
// description, read from GitHub, for the new builder's brief. o
// itself is not changed; one that cannot be read is told by number only.
func (w *RunWorkers) withEarlier(ctx context.Context, key string, o *scheduler.WorkOrder) *scheduler.WorkOrder {
	e := earlierOf(o)
	if e == nil || e.PR == 0 || w.d.cfg.GitHub == nil {
		return o
	}
	prs, err := w.d.cfg.GitHub(w.run.Repo)
	r, ok := prs.(PRReader)
	if err != nil || !ok {
		return o
	}
	p, err := r.Pull(ctx, e.PR)
	if err != nil {
		w.d.cfg.Log.Warn("read the earlier work's pull request", "ticket", key, "pr", e.PR, "err", err)
		return o
	}
	moved, earlier := *o, *e
	earlier.URL, earlier.Summary = cmp.Or(earlier.URL, p.URL), cmp.Or(earlier.Summary, p.Body)
	moved.Earlier = &earlier
	return &moved
}

// publish checks the remote branch holds the head the machine reported,
// then opens the pull request as the conductor, or keeps the one the
// ticket's earlier work has open, and ends the lease. The pull request
// names the branch it is from, which only the grant knows, so the
// scheduler can check it against a moved base. report is what the ticket's
// builder reported, for the record of one that changed no file.
func (w *RunWorkers) publish(ctx context.Context, t tracker.Ticket, res workerproto.Result, report string,
	g workerproto.WorkGrant) (github.PR, error) {
	pr, err := w.publishPR(ctx, t, res, report, g)
	if err != nil {
		return github.PR{}, err
	}
	pr.Branch = g.Plan.Branch
	return pr, nil
}

func (w *RunWorkers) publishPR(ctx context.Context, t tracker.Ticket, res workerproto.Result, report string,
	g workerproto.WorkGrant) (github.PR, error) {
	branch := g.Plan.Branch
	at, err := remoteHead(ctx, w.run.Remote, branch)
	if err != nil {
		return github.PR{}, w.pushedNothing(ctx, res, report, g, err)
	}
	if at != res.Head {
		return github.PR{}, fmt.Errorf("publish %s: the machine that built it reported %s pushed at %q, but the remote has it at %q", t.Key, branch, res.Head, at)
	}
	if e := g.Earlier; e != nil && e.PR != 0 {
		w.retitleKept(ctx, t, e.PR, res.Head)
		return w.keep(ctx, t, res, *e), nil
	}
	if w.d.cfg.GitHub == nil {
		return github.PR{}, fmt.Errorf("publish %s: this server opens no pull requests", t.Key)
	}
	prs, err := w.d.cfg.GitHub(w.run.Repo)
	if err != nil {
		return github.PR{}, fmt.Errorf("publish %s: %w", t.Key, err)
	}
	if open, ok := w.openOn(ctx, t.Key, prs, branch); ok {
		w.retitleKept(ctx, t, open.Number, res.Head)
		return w.keep(ctx, t, res, workerproto.EarlierWork{Branch: branch, PR: open.Number, URL: open.URL}), nil
	}
	if err := w.unchanged(ctx, res.Head, report, branch); err != nil {
		return github.PR{}, fmt.Errorf("publish %s: %w", t.Key, err)
	}
	title, err := w.title(ctx, prs, t, res.Head)
	if err != nil {
		return github.PR{}, fmt.Errorf("publish %s: %w", t.Key, err)
	}
	machine, _ := w.d.Holds(ctx, t.Key)
	pr, err := prs.Create(ctx, github.NewPR{Base: w.run.Base, Head: branch, Title: title, Body: prBody(res, machine)})
	if err != nil {
		return github.PR{}, fmt.Errorf("publish %s: %w", t.Key, err)
	}
	w.d.record(ctx, w.run.ID, t.Key, EventPROpened, openedBody{Machine: machine, Number: pr.Number, URL: pr.URL, Head: res.Head})
	if err := w.d.Revoke(ctx, res.Lease, fmt.Sprintf("built: pull request #%d is open", pr.Number)); err != nil {
		w.d.cfg.Log.Warn("end a built ticket's lease", "ticket", t.Key, "err", err)
	}
	return pr, nil
}

// unchanged returns a *ship.NoChange for a pushed branch that differs from
// the base by no file, which gets no pull request; nil when it has changes,
// or the run reads none.
func (w *RunWorkers) unchanged(ctx context.Context, head, report, branch string) error {
	if w.run.Unchanged == nil {
		return nil
	}
	commits, same, err := w.run.Unchanged(ctx, branch, head)
	if err != nil {
		return err
	}
	if !same {
		return nil
	}
	return &ship.NoChange{Branch: branch, Summary: report, Commits: commits}
}

// pushedNothing is why a result whose branch could not be read on the remote
// ends: a *ship.NoChange when there is no branch because the worker's builder
// committed nothing, its head holding no commit the base lacks, else missing.
// A worker pushes only a head that moved, so no commit means no branch.
func (w *RunWorkers) pushedNothing(ctx context.Context, res workerproto.Result, report string, g workerproto.WorkGrant,
	missing error) error {
	e := g.Earlier
	if !errors.Is(missing, errNoBranch) || (e != nil && e.PR != 0) || res.Head == "" || w.run.Unchanged == nil {
		return missing
	}
	commits, same, err := w.run.Unchanged(ctx, "", res.Head)
	if err != nil {
		return fmt.Errorf("%w; its head %q could not be read against the base: %w", missing, res.Head, err)
	}
	if !same || len(commits) > 0 {
		return missing
	}
	return fmt.Errorf("publish %s: %w", g.Ticket.Key, &ship.NoChange{Branch: g.Plan.Branch, Summary: report})
}

// OpenFinder finds the pull request open from a branch. *github.Client is
// one; without it a branch's open pull request the grant did not name is
// found only by gh pr create refusing a second.
type OpenFinder interface {
	FindOpen(ctx context.Context, head string) (github.PR, bool, error)
}

var _ OpenFinder = (*github.Client)(nil)

// openOn is the pull request open from branch that the grant did not name,
// as when a ticket was resumed into a new run before afm took up its
// earlier work; ok is false with none. One that cannot be read
// is logged and left to gh pr create, which refuses a second.
func (w *RunWorkers) openOn(ctx context.Context, key string, prs PROpener, branch string) (github.PR, bool) {
	f, ok := prs.(OpenFinder)
	if !ok {
		return github.PR{}, false
	}
	pr, found, err := f.FindOpen(ctx, branch)
	if err != nil {
		w.d.cfg.Log.Warn("look for a pull request open on the branch", "ticket", key, "branch", branch, "err", err)
		return github.PR{}, false
	}
	return pr, found
}

// keep ends a build of earlier work in the pull request it has open: the
// push already updated it, so none is opened, and the lease ends.
func (w *RunWorkers) keep(ctx context.Context, t tracker.Ticket, res workerproto.Result, e workerproto.EarlierWork) github.PR {
	machine, _ := w.d.Holds(ctx, t.Key)
	w.d.record(ctx, w.run.ID, t.Key, EventPRKept, openedBody{Machine: machine, Number: e.PR, URL: e.URL, Head: res.Head})
	if err := w.d.Revoke(ctx, res.Lease, fmt.Sprintf("built: pull request #%d is open", e.PR)); err != nil {
		w.d.cfg.Log.Warn("end a built ticket's lease", "ticket", t.Key, "err", err)
	}
	return github.PR{Number: e.PR, URL: e.URL}
}

func prBody(res workerproto.Result, machine string) string {
	return fmt.Sprintf("%s\n\nBuilt on the worker machine %s.\n", cmp.Or(strings.TrimSpace(res.Why), "Built by afm."), machine)
}

// remoteHead is the commit branch is at on remote, as git ls-remote reads
// it, the conductor's own look rather than the worker's word.
func remoteHead(ctx context.Context, remote, branch string) (string, error) {
	//nolint:gosec // G204: git with a fixed subcommand, on the run's own remote and branch.
	out, err := exec.CommandContext(ctx, "git", "ls-remote", remote, "refs/heads/"+branch).Output()
	if err != nil {
		return "", fmt.Errorf("read %s on the remote: %w", branch, err)
	}
	sha, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\t")
	if sha == "" {
		return "", fmt.Errorf("read %s on the remote: %w", branch, errNoBranch)
	}
	return sha, nil
}

var errNoBranch = errors.New("the remote has no such branch")

// The bodies of the desk's events.
type (
	grantedBody struct {
		Machine string `json:"machine"`
		Lease   string `json:"lease"`
		Task    string `json:"task"`
		Why     string `json:"why"`
	}
	placedBody struct {
		Machine string `json:"machine"`
		Why     string `json:"why"`
	}
	refusedBody struct {
		Machine string `json:"machine"`
		Lease   string `json:"lease,omitempty"`
		What    string `json:"what"`
		Why     string `json:"why"`
	}
	resultBody struct {
		Machine string `json:"machine"`
		Outcome string `json:"outcome"`
		Head    string `json:"head"`
		Why     string `json:"why"`
	}
	openedBody struct {
		Machine string `json:"machine"`
		Number  int    `json:"number"`
		URL     string `json:"url"`
		Head    string `json:"head"`
	}
)

// record writes one event about ticket key in run, its body v as JSON. A
// failed write is logged: the work matters more than its trace.
func (d *Desk) record(ctx context.Context, run int64, key, kind string, v any) {
	body, err := json.Marshal(v)
	if err == nil {
		_, err = d.st.AppendEvent(context.WithoutCancel(ctx), store.Event{RunID: run, Kind: kind, Subject: key, Body: string(body)})
	}
	if err != nil {
		d.cfg.Log.Warn("record a worker build's step", "ticket", key, "kind", kind, "err", err)
	}
}
