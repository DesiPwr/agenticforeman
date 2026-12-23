package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/reference"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/ship"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// result is what one ticket's build ended with. pr is set when a pull request
// is open and waiting for a merge; session is the builder's, and checked the
// base commit the branch is known to merge cleanly with, if any. ciRounds are
// the CI fix rounds the ticket has had.
type result struct {
	key      string
	t        tracker.Ticket
	sb       sandbox.Sandbox
	pr       *github.PR
	session  string
	checked  string
	ciRounds int
	attempt  int
	err      error
	stall    *stalled // set when the ticket stalled
	// refused is set when the store refused its builder, as the ticket
	// had one running: it is held, with its work left to that one.
	refused *stalled
	// wait is set when the builder ended its turn while claims wait for
	// their holders; waitPR is the ticket's pull request then, if any.
	wait   []store.LeaseWait
	waitPR int
	// requestWait is set when the review gate left the ticket waiting on
	// these ticket requests' decisions; waitPR is its pull request then.
	requestWait []int64
	// needs is set when the builder reported blocked naming these planned
	// tickets; blocked is its job, to stall if none of them is unmerged.
	needs   []string
	blocked *job
	// noChange is set when the branch changed no file: the ticket's record
	// is posted and it is done, with no pull request.
	noChange bool
	// held is why an operator's hold stopped the build, its ticket held.
	held string
	// refusedOn is the worker that refused the ticket before building it,
	// which the conductor then builds.
	refusedOn string
	// takenBack is set when refusedOn did not refuse the ticket but had
	// its lease taken back by the conductor, which also builds it then
	// rather than stall it.
	takenBack bool
	// carried is the earlier work a refused worker build was given, which
	// the conductor's build then takes up.
	carried *carried
}

// job is one ticket's build, or the update of its open pull request, in
// progress. attempt counts the builders the ticket has had; prev is the
// stall a retry's new builder starts from. In a base update, tip is the
// branch's commit on the remote the update started from and base the base
// commit it last fetched.
type job struct {
	s       *Scheduler
	t       tracker.Ticket
	sb      sandbox.Sandbox
	machine string // where it builds: the conductor, or the worker it was placed on
	session string
	pr      int
	attempt int
	prev    *stalled
	resumed *store.Resume // a person's request to resume the ticket, taken as it started
	carried *carried      // what an earlier start of afm left unfinished, if anything
	tip     string
	base    string
	// caughtUp is the base merged into the branch as the build started on
	// it, if it had to be.
	caughtUp *sandbox.Merge
	// pulled is the pull request's branch merged in from the remote as the
	// build started on it, if the remote had commits the branch lacked.
	pulled *sandbox.Merge
	// refs are the ticket's reference repo copies, once refsMade.
	refs     []reference.Checked
	refsMade bool
	// tooling are the gate's notes on tooling changes it allowed, which the
	// pull request carries.
	tooling []review.Finding
	// waived are the review findings a person waived, which the pull
	// request lists so the merger sees them.
	waived []review.Finding
	// ciStep are the criteria QA left for the CI step, which the pull
	// request lists.
	ciStep []review.CIStep
	// summary is the builder's latest summary, which the review gate is
	// shown as afm will publish it and a gate fix round's report replaces;
	// empty when this job's round gave none.
	summary string
	// fixRound names a CI or review fix round on an open pull request
	// (fixCI, fixReview), which starts with no lease and leases what its
	// push touches; empty for any other job.
	fixRound string
	// read is set once the job has read the ticket from the tracker again;
	// criteriaNote then tells the builder what changed, if anything did.
	read         bool
	criteriaNote string
	// untold is the diff of a change read but not yet given to the builder
	// in a prompt; publish records it for the next job (keepUntold).
	untold string
	// told are the decisions whose answers this job gave its builder after
	// it reported blocked (see answerBlocked).
	told map[int64]bool
	// sourceRefused is set once this job refused its builder's wait for the
	// ticket it was split off (see refuseSourceWait).
	sourceRefused bool
	// atReview is set once the build is done and its review gate is next,
	// and gateRan once a gate run gave an outcome: a stall between the two,
	// a gate refused or never run, leaves the review, not a build, as the
	// ticket's next step.
	atReview bool
	gateRan  bool
}

// build takes one ticket from ready to an open pull request. Anything that
// goes wrong stalls the ticket, except an auth failure, the usage cap or a
// cancel, which interrupt it and send it back to the ready state, and a
// claim kept waiting, which pauses it. prev, when set, is the stall this
// build retries.
func (s *Scheduler) build(ctx context.Context, t tracker.Ticket, prev *stalled) result {
	j := &job{s: s, t: t, attempt: 1, machine: s.placedOn(t.Key)}
	if prev != nil {
		j.attempt, j.prev, j.pr, j.resumed = prev.attempt+1, prev, prev.pr, prev.bounce
	}
	pr, err := j.run(ctx)
	return j.result(ctx, pr, err)
}

// buildCarried is build for a ticket an earlier start left unfinished, on
// its branch and in its session, keeping its pull request and attempts; nil
// c is a first build.
func (s *Scheduler) buildCarried(ctx context.Context, t tracker.Ticket, c *carried) result {
	if c == nil {
		return s.build(ctx, t, nil)
	}
	j := &job{s: s, t: t, attempt: max(c.attempt, 1), pr: c.pr, carried: c, machine: s.placedOn(t.Key)}
	pr, err := j.run(ctx)
	return j.result(ctx, pr, err)
}

// result is how the job's build ended.
func (j *job) result(ctx context.Context, pr github.PR, err error) result {
	var w *waitingError
	var rw *requestWaitError
	var none *ship.NoChange
	if errors.As(err, &none) {
		// A record that cannot be posted stalls the ticket: finishing it
		// would lose what its builder recorded.
		if err = j.lane().Shipper.RecordNoChange(ctx, j.t.Key, none); err == nil {
			j.s.healthPassed(ctx, cmp.Or(j.machine, Conductor), j.t.Key)
			return result{key: j.t.Key, t: j.t, sb: j.sb, session: j.session, attempt: j.attempts(), noChange: true}
		}
	}
	switch {
	case err == nil:
		j.s.healthPassed(ctx, cmp.Or(j.machine, Conductor), j.t.Key)
		return result{key: j.t.Key, t: j.t, sb: j.sb, pr: &pr, session: j.session, attempt: j.attempts()}
	case errors.As(err, &w):
		// Even on a cancel: the run's end refuses its claims.
		return j.waitResult(w)
	case errors.As(err, &rw):
		return result{key: j.t.Key, t: j.t, sb: j.sb, session: j.session, attempt: j.attempts(), err: err,
			requestWait: rw.decisions(), waitPR: j.pr}
	case ctx.Err() != nil && heldCause(ctx) != nil:
		return j.heldResult(ctx, heldCause(ctx))
	case usageRefused(err) && ctx.Err() == nil:
		// It waits on usage rather than end the run.
		return j.stalledResult(ctx, err)
	case errors.Is(err, runtime.ErrAuth), errors.Is(err, runtime.ErrUsageCap), ctx.Err() != nil:
		j.interrupt(ctx, err)
		return result{key: j.t.Key, sb: j.sb, err: err}
	case errors.Is(err, store.ErrBuilderRunning):
		// The worktree and its stack are the running builder's, so the
		// stall's recovery ref and teardown are not made over it.
		j.s.log.Error("refused a second builder: the ticket has one running", "ticket", j.t.Key, "session", j.session, "err", err)
		return result{key: j.t.Key, t: j.t, sb: j.sb, err: err, refused: &stalled{t: j.t, sb: j.sb, pr: j.pr, attempt: j.attempts(),
			cause: asHold(HoldInterrupted, err), kept: fmt.Sprintf("worktree %s, with the builder running in it", j.sb.Dir), session: j.session}}
	}
	// Only the conductor knows whether they merged, so it decides.
	// A split that still reports needing its source merged is not put to
	// wait for it, which waits for the split.
	src := j.s.splitSources(ctx)[j.t.Key]
	needs := slices.DeleteFunc(j.s.reportedNeeds(j.t.Key, err), func(k string) bool { return k == src })
	if len(needs) > 0 {
		return result{key: j.t.Key, t: j.t, sb: j.sb, session: j.session, attempt: j.attempts(), err: err, needs: needs, blocked: j}
	}
	return j.stalledResult(ctx, err)
}

// stalledResult stalls the ticket and returns the result that says so.
func (j *job) stalledResult(ctx context.Context, err error) result {
	return result{key: j.t.Key, sb: j.sb, err: err, stall: j.stall(ctx, err)}
}

// run builds the ticket, recording each step's time as it goes.
func (j *job) run(ctx context.Context) (pr github.PR, err error) {
	j.step(ctx, store.StepStart)
	defer func() { j.endSteps(ctx, err) }()
	return j.steps(ctx)
}

func (j *job) steps(ctx context.Context) (github.PR, error) {
	s := j.s
	s.save(ctx, store.Ticket{Key: j.t.Key, State: StateBuilding, Attempts: j.attempts()})
	if err := s.moveTo(ctx, j.t.Key, s.cfg.InProgressState); err != nil {
		return github.PR{}, fmt.Errorf("move to %s: %w: %w", s.cfg.InProgressState, ErrTracker, err)
	}
	// The resume is taken only once its worktree exists, so a build that
	// never started leaves it for a later run.
	pending := j.pendingResume(ctx)
	j.step(ctx, store.StepStack)
	sb, err := j.createSandbox(ctx, pending)
	// A stack that failed its health check still leaves a worktree, which
	// the stall keeps with a recovery ref.
	j.sb = sb
	if err != nil {
		return github.PR{}, fmt.Errorf("create sandbox: %w", err)
	}
	if pending != nil {
		j.takeResume(ctx)
	}
	j.saveState(ctx, StateBuilding, j.pr)
	j.pullBranch(ctx)
	j.catchUp(ctx)

	if err := j.buildStep(ctx); err != nil {
		return github.PR{}, err
	}
	// The gate runs the checks, then QA and review: it says when the
	// checks passed, which begins the review step.
	j.step(ctx, store.StepChecks)
	j.atReview = true
	if err := j.review(ctx); err != nil {
		return github.PR{}, err
	}
	j.atReview = false
	j.step(ctx, store.StepPR)
	return j.publish(ctx, j.summary)
}

// buildStep has the ticket built and keeps the build's summary. A retry
// whose stall left the review as the next step, its build done and its
// gate refused or never run, builds nothing: the review alone goes on, on
// the work the stall kept, with the summary its builder gave.
func (j *job) buildStep(ctx context.Context) error {
	if p := j.prev; p != nil && p.reviewNext {
		j.s.log.Info("the ticket's next step is its review, so no builder starts", "ticket", j.t.Key)
		// The stalled job's own session, never one looked up in the
		// store, which also holds sessions that live on workers.
		j.summary, j.session = p.summary, p.session
		return nil
	}
	j.step(ctx, store.StepBuild)
	summary, err := j.buildHere(ctx)
	if err != nil {
		return err
	}
	if err := j.checkCaughtUp(ctx); err != nil {
		return err
	}
	j.summary = summary
	return nil
}

// buildHere has the ticket built: by the worker it was placed on, whose
// pushed work the worktree then holds, or else by the conductor's builder,
// from whatever workers pushed. It returns the build's summary.
func (j *job) buildHere(ctx context.Context) (string, error) {
	done, summary, err := j.buildRemotely(ctx)
	if err != nil || done {
		return summary, err
	}
	rep, err := j.buildTurns(ctx)
	if err != nil {
		return "", err
	}
	return rep.Summary, nil
}

// review runs the review gate on the worktree as it stands, then has the DB
// agent review any schema change before the push. Every push goes through
// it. A change the DB agent refuses goes back to the builder with the reason
// and through both again, at most dbRounds times.
func (j *job) review(ctx context.Context) error {
	for round := 1; ; round++ {
		if err := j.gate(ctx); err != nil {
			return err
		}
		why, refused, err := j.dbReview(ctx, round)
		if err != nil || !refused {
			return err
		}
		if err := j.fixSchema(ctx, why, round); err != nil {
			return err
		}
	}
}

// gate runs the review gate on the worktree as it stands.
func (j *job) gate(ctx context.Context) error {
	s := j.s
	s.nextStep(j.t.Key)
	j.gateRan = false
	lane := j.lane()
	refs, err := j.freshReferences(ctx)
	if err != nil {
		return err
	}
	// Every review round judges the criteria as the tracker has them now.
	j.readTicket(ctx)
	outcome, err := lane.Gate.Run(ctx, review.Input{
		Key: j.t.Key, Criteria: tracker.Criteria(j.t.Description), Dir: j.sb.Dir, BuilderSession: j.session,
		Base: lane.Base, Env: sandboxEnv(j.sb), Stack: stackBrief(j.sb), Slots: s.scale,
		ReadDirs: referenceDirs(refs), References: reference.Brief(refs),
		Blockers:     s.blockerStates(ctx, j.t.Key, s.blockersOf(j.t.Key)),
		Requested:    func(ctx context.Context) []review.Requested { return s.requested(ctx, j.t.Key) },
		Reread:       j.rereadCriteria,
		MergeBase:    j.mergeForGate,
		ChecksPassed: func(ctx context.Context) { j.step(ctx, store.StepReview) },
		Allowed:      j.gateAllowed(ctx),
		Waivers:      func(ctx context.Context) []review.Waiver { return s.reviewWaivers(ctx, j.t.Key) },
		// afm pushes and writes the pull request only after the gate
		// passes, so the gate judges the text it will publish.
		PR: j.ownPR(), Summary: j.summary, Published: j.published,
		BuilderTurn: func(ctx context.Context, res runtime.Result) { j.record(context.WithoutCancel(ctx), res) },
		FreshBuilder: func(ctx context.Context) (string, string) {
			return j.freshBrief(ctx, refs), builderPrompt(j.t)
		},
	})
	j.summary = cmp.Or(outcome.Summary, j.summary)
	if err != nil {
		return fmt.Errorf("review gate: %w", err)
	}
	j.gateRan = true
	if len(outcome.Waiting) > 0 {
		return &requestWaitError{outcome: outcome}
	}
	// A pack-named MCP server the gate or the builder could not reach holds
	// the ticket for the operator, even when the gate passed without it,
	// as the pack may let its skill skip what needed it.
	if servers := unreachableServers(j.unreachableSince(ctx)); len(servers) > 0 {
		return asHold(HoldMCP, fmt.Errorf("the MCP server %s could not be reached during the review gate", strings.Join(servers, ", ")))
	}
	// A review that could not run is the operator's to decide, not the
	// builder's to fix.
	if outcome.Incomplete != "" {
		return asHold(HoldReview, gateIncomplete{outcome: outcome})
	}
	if !outcome.Passed {
		return gateStall(outcome)
	}
	j.tooling = outcome.ToolingNotes()
	j.waived = outcome.Waived()
	j.ciStep = outcome.CIStep
	return nil
}

// shipTicket is the ticket as the pull request carries it.
func (j *job) shipTicket() ship.Ticket {
	return ship.Ticket{Key: j.t.Key, Title: j.t.Title, URL: j.t.URL, Description: j.t.Description}
}

// prSummary is summary with afm's own sections, as publish writes it.
func (j *job) prSummary(ctx context.Context, summary string) string {
	return j.localRuns(ctx, withCIStep(withWaived(withToolingNotes(summary, j.tooling), j.waived), j.ciStep))
}

// pushSummary is the summary a push carries. A round with no builder
// summary on an open pull request carries none: ship writes a push's
// summary over the open pull request's, and afm's sections alone would
// replace the builder's summary there.
func (j *job) pushSummary(ctx context.Context, summary string) string {
	if strings.TrimSpace(summary) == "" && j.ownPR() != 0 {
		return ""
	}
	return j.prSummary(ctx, summary)
}

// published is the pull request description afm will open from summary,
// with its own sections and the builder's, which the review gate judges
// any rule about the pull request's text by.
func (j *job) published(ctx context.Context, summary string) string {
	return ship.Body(j.shipTicket(), ship.Work{Summary: j.prSummary(ctx, summary), Follows: j.follows(),
		Sections: j.s.prSections(ctx, j.t.Key)})
}

// withCIStep adds to the pull request's summary the criteria QA left for
// the CI step, which afm checks once CI finishes.
func withCIStep(summary string, steps []review.CIStep) string {
	if len(steps) == 0 {
		return summary
	}
	var b strings.Builder
	b.WriteString(strings.TrimSpace(summary))
	b.WriteString("\n\n## Checked at the CI step\n\nQA left these for afm to check once this pull request's CI finishes:\n\n")
	review.WriteCIStep(&b, steps)
	return strings.TrimSpace(b.String())
}

// withToolingNotes adds to the pull request's summary which rule allowed
// each tooling change the criteria do not name.
func withToolingNotes(summary string, notes []review.Finding) string {
	if len(notes) == 0 {
		return summary
	}
	var b strings.Builder
	b.WriteString(strings.TrimSpace(summary))
	b.WriteString("\n\n## Tooling changes\n\n")
	for _, n := range notes {
		fmt.Fprintf(&b, "- %s: %s\n", n.Where(), n.Summary)
	}
	return strings.TrimSpace(b.String())
}

// withWaived adds to the pull request's summary each review finding a
// person waived, with who and their note, so the merger sees it.
func withWaived(summary string, waived []review.Finding) string {
	if len(waived) == 0 {
		return summary
	}
	var b strings.Builder
	b.WriteString(strings.TrimSpace(summary))
	b.WriteString("\n\n## Review findings waived by a person\n\nThe review gate raised these as must-fix; a person kept the change:\n\n")
	for _, f := range waived {
		fmt.Fprintf(&b, "- %s: %s\n", f.Where(), f.Summary)
	}
	return strings.TrimSpace(b.String())
}

// publish pushes the branch, opening its pull request or finding the one
// already open, and tears the sandbox down. A base that conflicts with the
// branch is merged in first, and so is one the repo's pre-push hook says
// it does not merge cleanly with, once (mergeBeforePush). A push refused
// for its commit subjects goes back to the builder to commit again, at
// most commitRounds times, and one the hook refused for findings in the
// change goes back to it to fix them, for the ticket's fix rounds
// (fixHookFindings).
func (j *job) publish(ctx context.Context, summary string) (github.PR, error) {
	s := j.s
	// A round that gave none publishes the summary a gate fix round
	// reported, as the gate was shown it.
	summary = cmp.Or(summary, j.summary)
	if err := j.leasePush(ctx); err != nil {
		return github.PR{}, fmt.Errorf("publish: %w", err)
	}
	// A pull request a person merged while this round or turn ran ends the
	// ticket: nothing is merged in, pushed or opened for it.
	if pr, ok := j.mergedMeanwhile(ctx); ok {
		return j.endMerged(ctx, pr), nil
	}
	var pr github.PR
	p := pushRounds{commit: 1, hook: 1}
	for {
		if err := j.mergeBeforePush(ctx, p.refusal); err != nil {
			return github.PR{}, fmt.Errorf("publish: %w", err)
		}
		p.refusal = nil
		// The pull request carries the ticket as the tracker has it now.
		j.readTicket(ctx)
		var err error
		pr, err = j.lane().Shipper.Publish(ctx, j.shipTicket(),
			ship.Work{Dir: j.sb.Dir, Branch: j.sb.Branch, Summary: j.pushSummary(ctx, summary), Follows: j.follows(),
				Sections: s.prSections(ctx, j.t.Key), PR: j.ownPR()})
		if errors.Is(err, ship.ErrMerged) {
			return j.endMerged(ctx, pr), nil
		}
		if err == nil {
			break
		}
		if err := j.afterRefusal(ctx, j.holdUncommitted(ctx, err), &p); err != nil {
			return github.PR{}, fmt.Errorf("publish: %w", err)
		}
	}
	j.pr = pr.Number
	j.keepUntold(ctx)
	j.saveState(ctx, StateReview, pr.Number)
	s.leaveResumedElsewhere(ctx, j.t.Key, pr.Number)
	// The ticket is ready: its stack and worktree go, its branch is on GitHub.
	if err := j.lane().Sandboxes.Ready(ctx, j.sb); err != nil {
		s.log.Warn("tear down sandbox", "ticket", j.t.Key, "err", err)
	}
	return pr, nil
}

// pushRounds is what publish's refused pushes have had so far. refusal is
// a push the hook refused as not merging cleanly, which the next pass
// merges the base for; hookMerged says one already did. commit and hook
// are the next commit rewrite round and hook findings fix round.
type pushRounds struct {
	refusal    error
	hookMerged bool
	commit     int
	hook       int
}

// afterRefusal readies the next push after err refused one, or returns
// why there is none.
func (j *job) afterRefusal(ctx context.Context, err error, p *pushRounds) error {
	if errors.Is(err, github.ErrNotMergeable) && !p.hookMerged && j.lane().Bases != nil {
		p.refusal, p.hookMerged = err, true
		return nil
	}
	if found, ok := asHookRefused(err); ok {
		p.hook++
		return j.fixHookFindings(ctx, found, p.hook-1)
	}
	refused, ok := asRefused(err)
	if !ok || p.commit > commitRounds {
		return err
	}
	p.commit++
	return j.rewriteCommits(ctx, refused, p.commit-1)
}

// buildTurns runs the builder, resuming it once if it hit its time cap or
// crashed, and once if it ended without a report, as the design's failure
// table says.
func (j *job) buildTurns(ctx context.Context) (*runtime.Report, error) {
	j.readTicket(ctx)
	refs, err := j.references(ctx)
	if err != nil {
		return nil, err
	}
	brief, err := j.brief(ctx, refs)
	if err != nil {
		return nil, err
	}
	res, err := j.firstTurn(ctx, runtime.Request{
		Dir: j.sb.Dir, Brief: brief + retryBrief(j.prev) + j.notes(), Prompt: builderPrompt(j.t), Args: j.builderArgs(ctx),
		Agent: runtime.BuilderFor(j.t.Key),
	})
	j.record(ctx, res)
	return j.turnsEnded(ctx, res, err)
}

// brief is the role a new builder of the job's ticket is given.
func (j *job) brief(ctx context.Context, refs []reference.Checked) (string, error) {
	s := j.s
	contracts, err := s.contractsToWrite(ctx, j.t)
	if err != nil {
		return "", err
	}
	onBase, err := s.builtOnBase(ctx, j.t.Key)
	if err != nil {
		return "", err
	}
	elsewhere, err := s.frozenElsewhere(ctx, j.t.Key)
	if err != nil {
		return "", err
	}
	brief := builderBrief(j.sb, j.lane().CommitShape, contracts, onBase) + frozenElsewhereBrief(elsewhere) + reference.Brief(refs)
	if set, ok := j.checkSet(); ok {
		j.recordChecks(ctx, set)
		brief += checksBrief(set)
	}
	return brief, nil
}

// freshBrief is brief for a gate fix round, which goes on without the
// contracts when they cannot be read rather than hold the ticket.
func (j *job) freshBrief(ctx context.Context, refs []reference.Checked) string {
	brief, err := j.brief(ctx, refs)
	if err != nil {
		j.s.log.Warn("read the contracts for a new builder's brief", "ticket", j.t.Key, "err", err)
		brief = builderBrief(j.sb, j.lane().CommitShape, nil, nil) + reference.Brief(refs)
	}
	return brief + j.notes()
}

// turnsEnded judges how a builder's turn ended. A claim kept waiting ends
// the build for now, whatever the builder reported, so its session can go on
// once the claim is granted.
func (j *job) turnsEnded(ctx context.Context, res runtime.Result, err error) (*runtime.Report, error) {
	if prompt, ok := recoverPrompt(ctx, err); ok && j.session != "" {
		if res, err = j.resume(ctx, prompt); err != nil {
			return nil, fmt.Errorf("builder failed again after a resume: %w", err)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("builder failed: %w", err)
	}
	if waits := j.claimWaits(ctx); len(waits) > 0 {
		return nil, &waitingError{waits: waits}
	}
	if res, err = j.answeredTurn(ctx, res); err != nil {
		return nil, err
	}
	if waits := j.claimWaits(ctx); len(waits) > 0 {
		return nil, &waitingError{waits: waits}
	}
	if res, err = j.claimsRuled(ctx, res); err != nil {
		return nil, err
	}
	if res, err = j.reported(ctx, res); err != nil {
		return nil, err
	}
	if res, err = j.answerBlocked(ctx, res); err != nil {
		return nil, fmt.Errorf("builder failed: %w", err)
	}
	if res, err = j.refuseSourceWait(ctx, res); err != nil {
		return nil, fmt.Errorf("builder failed: %w", err)
	}
	if res, err = j.reported(ctx, res); err != nil {
		return nil, err
	}
	rep := j.checkUnfinished(ctx, res.Report)
	if rep.Status != "done" {
		return nil, &reportedError{status: rep.Status, summary: rep.Summary}
	}
	j.s.turnEnded(j.t.Key)
	return rep, nil
}

// reported asks a builder whose turn ended with no report for one, once.
func (j *job) reported(ctx context.Context, res runtime.Result) (runtime.Result, error) {
	if res.Report != nil {
		return res, nil
	}
	res, err := j.resume(ctx, "End your reply with your afm-report block saying how the ticket stands.")
	if err != nil {
		return res, fmt.Errorf("builder failed: %w", err)
	}
	if res.Report == nil {
		return res, errors.New("builder ended twice with no afm-report block")
	}
	return res, nil
}

// answeredTurn goes on with the answers when the turn ended waiting on the
// architect or a person, rather than judging it on a report it could not
// give. A wait that holds or pauses the ticket is returned as it is.
func (j *job) answeredTurn(ctx context.Context, res runtime.Result) (runtime.Result, error) {
	res, err := j.awaitAnswers(ctx, res, true)
	var w *waitingError
	if err == nil || unanswered(err) || errors.As(err, &w) {
		return res, err
	}
	return res, fmt.Errorf("builder failed: %w", err)
}

// recoverPrompt says how to resume a builder whose first turn failed, and
// whether to. A time cap or a crash is resumed; an auth failure, the usage
// cap, a cancel or an unhandled blocking message is not, since resuming
// cannot fix it, and neither is a builder refused as the ticket has one
// running, since resuming would be a second builder.
func recoverPrompt(ctx context.Context, err error) (string, bool) {
	switch {
	case err == nil, ctx.Err() != nil,
		errors.Is(err, runtime.ErrAuth), errors.Is(err, runtime.ErrUsageCap),
		errors.Is(err, runtime.ErrBlockingUnhandled), errors.Is(err, store.ErrBuilderRunning):
		return "", false
	case errors.Is(err, runtime.ErrTimeCap):
		return "You were stopped at your time cap. Finish the ticket, commit, and end with your afm-report block.", true
	}
	return "Your last turn ended unexpectedly. Check the worktree, finish the ticket, commit, and end with your afm-report block.", true
}

// resume goes on with the builder's session. A job whose first turn this
// is, such as a fix or review round's, reads the ticket again first and
// tells the builder what changed in it.
func (j *job) resume(ctx context.Context, prompt string) (runtime.Result, error) {
	if !j.read {
		j.readTicket(ctx)
	}
	if j.untold != "" {
		prompt = strings.TrimPrefix(j.criteriaNote, "\n") + prompt
		j.untold = ""
	}
	res, err := j.s.d.Builder.Resume(ctx, runtime.Request{
		Dir: j.sb.Dir, SessionID: j.session, Prompt: prompt, Args: j.builderArgs(ctx),
		Agent: runtime.BuilderFor(j.t.Key),
	})
	j.record(ctx, res)
	return res, err //nolint:wrapcheck // the caller wraps with what the resume was for
}

// record keeps the builder's session id so later turns, and later runs, can
// resume it.
func (j *job) record(ctx context.Context, res runtime.Result) {
	if res.SessionID == "" || res.SessionID == j.session {
		return
	}
	j.session = res.SessionID
	err := j.s.d.Store.SaveSession(ctx, store.Session{
		ID: res.SessionID, RunID: j.s.cfg.RunID, TicketKey: j.t.Key, Role: "builder", Runtime: j.s.cfg.Runtime,
	})
	if err != nil {
		j.s.log.Warn("record session", "ticket", j.t.Key, "err", err)
	}
}

func (j *job) saveState(ctx context.Context, state string, pr int) {
	j.s.save(ctx, store.Ticket{Key: j.t.Key, State: state, Branch: j.sb.Branch, PR: pr, Attempts: j.attempts()})
}

// attempts is how many builders the ticket has had; a job that never set
// it is on the first.
func (j *job) attempts() int { return max(j.attempt, 1) }

// keep records a recovery ref for the worktree, if one was made, and
// returns it with where the work is.
func (j *job) keep(ctx context.Context) (string, string) {
	if j.sb.Dir == "" {
		return "", "no worktree was made"
	}
	ref, err := j.lane().Sandboxes.Fail(ctx, j.sb)
	if err != nil {
		j.s.log.Warn("recovery ref", "ticket", j.t.Key, "err", err)
		return "", fmt.Sprintf("worktree %s (recovery ref failed: %v)", j.sb.Dir, err)
	}
	return ref, fmt.Sprintf("worktree %s, recovery ref %s", j.sb.Dir, ref)
}

// stall leaves the ticket in progress, with why and where the work is, and
// returns the stall for the conductor to decide.
func (j *job) stall(ctx context.Context, cause error) *stalled {
	ctx = context.WithoutCancel(ctx)
	seen := j.unreachableSince(ctx)
	cause = withNotGranted(withUnreachable(cleanCause(cause), seen), j.notGrantedSince(ctx))
	ref, kept := j.keep(ctx)
	if usageRefused(cause) {
		j.pauseForUsage(ctx, cause, kept)
	} else {
		j.saveState(ctx, StateStalled, j.pr)
		j.s.log.Warn("stalled", "ticket", j.t.Key, "err", cause, "kept", kept)
	}
	st := &stalled{t: j.t, sb: j.sb, pr: j.pr, attempt: j.attempts(), cause: cause, ref: ref, kept: kept,
		session: j.session, tip: j.tip, servers: unreachableServers(seen), skips: gateSkips(cause),
		reviewNext: j.atReview && !j.gateRan, summary: j.summary}
	if j.bounced() {
		st.bounce = j.resumed
	}
	if ref != "" {
		changed, err := j.lane().Sandboxes.Changed(ctx, j.sb, ref)
		if err != nil {
			j.s.log.Warn("read what the stalled work changed", "ticket", j.t.Key, "err", err)
			changed = fmt.Sprintf("(could not be read: %v)", err)
		}
		st.changed = changed
	}
	return st
}

// interrupt sends the ticket back to the ready state so a later run picks it
// up, keeping the work and any open pull request. Its leases are released
// as a stop's, so the run, continued, gives them back.
func (j *job) interrupt(ctx context.Context, cause error) {
	// One stopped for its merge is not sent back: the run collects it as
	// waiting on its pull request (endForMerge).
	if mergeStopCause(ctx) != nil {
		return
	}
	// One an operator's hold stopped, in a round on its pull request, is held.
	if h := heldCause(ctx); h != nil {
		j.hold(ctx, h)
		return
	}
	ctx = context.WithoutCancel(ctx)
	_, kept := j.keep(ctx)
	j.saveState(ctx, StateInterrupted, j.pr)
	j.s.stopLeases(ctx, j.t.Key)
	if err := j.s.moveTo(ctx, j.t.Key, j.s.cfg.Query.State); err != nil {
		j.s.log.Warn("return to ready", "ticket", j.t.Key, "err", err)
	}
	j.s.log.Warn("interrupted", "ticket", j.t.Key, "err", cause, "kept", kept)
}
