// Package review is the gate a built branch passes before it gets a pull
// request: the repo's checks first, then QA against the ticket's criteria,
// then a reviewer agent. Failed checks, QA findings and must-fix review
// findings go back to the same builder session for a fixed number of rounds,
// or to a new builder when no session was recorded; after that the ticket
// stalls with what is still open.
package review

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/checkproc"
	"github.com/DesiPwr/agenticforeman/internal/checkrun"
	"github.com/DesiPwr/agenticforeman/internal/gatenotes"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/testcmd"
)

// Agent starts QA and the reviewer and resumes the builder. Any
// runtime.Runtime is one, as is a runtime.Driver.
type Agent interface {
	Start(ctx context.Context, req runtime.Request) (runtime.Result, error)
	Resume(ctx context.Context, req runtime.Request) (runtime.Result, error)
}

// Check is one of the repo's own commands, such as "make lint" or "make test",
// run with sh in the worktree. A non-zero exit fails it. Coverage is whatever
// the repo's commands enforce (this repo's `make test` fails under 80%).
type Check struct {
	Name    string
	Command string
	// PreparesStack marks an in-stack check that builds the stack's own
	// state, such as setup, migrate or seed. Its result holds for the
	// stack it ran in, not the commit, so the gate runs it before the
	// other in-stack checks and never reuses it on a stack created since
	//.
	PreparesStack bool
}

// Config is the gate's checks, how many fix rounds the builder gets, and how
// long one check may run. QABrief and ReviewerBrief replace afm's own briefs
// when set, which is where a pack's QA and review standard plug in; they must
// still ask for an afm-qa and an afm-review block.
type Config struct {
	Checks        []Check
	MaxRounds     int
	CheckTimeout  time.Duration
	QAArgs        []string // CLI flags for QA, which runs checks but must not edit
	ReviewerArgs  []string // CLI flags for the reviewer, which must not edit
	BuilderArgs   []string // CLI flags for the builder's fix rounds
	TestCommand   string   // the one-test command QA's tools allow, told to QA; empty means none
	QABrief       string
	ReviewerBrief string
	// GateSkill, when set, is a pack's own review skill as Claude Code
	// invokes it (such as "team:branch-review --unattended"), run as the
	// review in place of afm's built-in prompt, and GateBase the branch it
	// is given with --base when the line names none. ReviewerArgs must then
	// let the reviewer invoke skills.
	GateSkill string
	GateBase  string
	// GateMaySkip are what the gate skill may report as not run without
	// holding the ticket, and GateMustRun what it must have run: a not-run
	// item naming one of these holds it even when GateMaySkip names it
	// too. With neither, anything not run holds the ticket.
	GateMaySkip []string
	GateMustRun []string
	// GateRanArg, when set, is the flag the gate skill is given the file
	// listing the checks afm ran and passed on the commit it reviews with,
	// and GateNotesArg the flag it is given its notes folder with. Every
	// gate skill is told its notes folder in its prompt.
	GateRanArg   string
	GateNotesArg string
	// GateWithQA starts the gate skill alongside QA once the checks pass,
	// GateTimeCap stops a gate skill running longer and holds the ticket
	// (zero is no cap), and GateSkipsQA leaves out afm's QA for a ticket a
	// gate skill reviews.
	GateWithQA  bool
	GateTimeCap time.Duration
	GateSkipsQA bool
	// StackTest says the run tests inside the stack, so the gate reviewer
	// is told to run integration tests through the hub's stack_test.
	StackTest bool
	// StackChecks run inside the ticket's stack, after Checks, through
	// InStack, so tests that dial fixed localhost ports reach the ticket's
	// own services.
	StackChecks []Check
	InStack     InStack
	// Stack, when set, names the ticket's stack as it is now, a name that
	// changes whenever the stack is created again; empty when there is
	// none or it cannot be read. Without it a check that prepares the
	// stack is never reused.
	Stack func(ctx context.Context, key string) string
	// LocalChecks are the checks the repo runs only locally or by hand,
	// never on a pull request. The gate does not run them; QA is
	// told afm's record of each builder run_check run on the commit, and a
	// gate skill finds the passing ones in its ran-checks file.
	LocalChecks []Check
	// Record, when set, is given each QA and review round's findings as an
	// EventQAFindings or EventReviewFindings event body, so the ticket page
	// can show what was found and whether a later round cleared it.
	Record func(ctx context.Context, key, kind, body string)
	// LastResult, when set, gives the newest result of the ticket's check
	// name, from run_check or the gate itself. One that passed on the
	// worktree as it still is counts as passed without the check running
	// again.
	LastResult func(ctx context.Context, key, name string) (checkrun.Result, bool)
	// Groups, when set, records each check's process group while it runs,
	// so a restart stops one this afm left behind.
	Groups *checkproc.Recorder
}

// InStack runs a command inside a ticket's stack and gives back its result:
// its output, whether it passed, and how it ended, which tells a host-side
// failure from the tests' own. An error means it could not run at all.
type InStack interface {
	RunInStack(ctx context.Context, key, name, command string, timeout time.Duration) (sandbox.CheckRun, error)
}

// Gate runs the review loop. It is safe for concurrent use.
type Gate struct {
	agent Agent
	cfg   Config

	// rounds and checkTimeout are MaxRounds and CheckTimeout as a run's
	// settings last set them.
	rounds       atomic.Int64
	checkTimeout atomic.Int64
}

// SetLimits changes the fix rounds and check timeout from each build's next
// round on. A value that cannot be one keeps the old.
func (g *Gate) SetLimits(rounds int, checkTimeout time.Duration) {
	if rounds >= 0 {
		g.rounds.Store(int64(rounds))
	}
	if checkTimeout > 0 {
		g.checkTimeout.Store(int64(checkTimeout))
	}
}

// CheckList is what the gate runs: its checks, its in-stack checks, the
// one-test command and how long one check may run.
type CheckList struct {
	Checks      []Check
	StackChecks []Check
	TestCommand string
	Timeout     time.Duration
}

// CheckList says which checks the gate runs, with the check timeout as a
// run's settings last set it.
func (g *Gate) CheckList() CheckList {
	return CheckList{Checks: g.cfg.Checks, StackChecks: g.cfg.StackChecks, TestCommand: g.cfg.TestCommand, Timeout: g.timeout()}
}

func (g *Gate) maxRounds() int { return int(g.rounds.Load()) }

func (g *Gate) timeout() time.Duration { return time.Duration(g.checkTimeout.Load()) }

// Input is one built ticket: its key and criteria, its worktree, the
// builder's session, and the base the branch is compared with. Env is added
// to every check's environment so checks reach the ticket's own stack, and
// Stack tells QA where that stack listens. Slots, when set, is where QA and
// the reviewer wait for a free agent of their role.
type Input struct {
	Key            string
	Criteria       string
	Dir            string
	BuilderSession string
	Base           string
	Env            []string
	Stack          string
	Slots          Slots
	// ReadDirs are reference repos' read-only copies QA, the gate skill and
	// the builder's fix rounds may read, and References tells QA and the
	// gate skill where each is.
	ReadDirs   []string
	References string
	// Blockers tells QA how GitHub has the pull requests of the ticket's
	// blockers built in other repos: merged or not, and as which commit.
	Blockers string
	// Requested, when set, gives the ticket's criteria under an open
	// ticket request: findings on them are set aside, and the ticket waits
	// on the request's decision rather than stalling.
	Requested func(ctx context.Context) []Requested
	// Reread, when set, reads the ticket's criteria from the tracker again
	// before each QA and review, so a criterion moved off the ticket mid-way
	// is not judged. note is non-empty on the read that saw a change, and
	// goes to the builder in its next fix prompt.
	Reread func(ctx context.Context) (criteria, note string)
	// MergeBase, when set, merges the base's newest commit into the branch
	// when the base moved, having the builder resolve any conflict as a
	// base-merge task, and reports whether it merged. The gate calls it
	// before each round's checks, and again when they fail: a failure a
	// merge clears was the branch not merging into the base, not the
	// builder's to fix, so it costs no fix round.
	MergeBase func(ctx context.Context) (bool, error)
	// ChecksPassed, when set, is called each round the checks pass, as QA
	// and review begin, so the build's step times part the checks from the
	// review. Nil changes nothing.
	ChecksPassed func(ctx context.Context)
	// Allowed are the not-run items a person let the gate skip for this
	// ticket in earlier rounds; a reworded one is skipped too, unless it
	// names a gate_must_run check.
	Allowed []Allowance
	// Waivers, when set, gives the findings a person waived on the ticket,
	// read before each QA and review: they are told to both, and a must-fix
	// one covers is turned into a should-fix saying who waived it.
	Waivers func(ctx context.Context) []Waiver
	// PR is the ticket's pull request opened in an earlier round, or 0
	// when none is open yet. afm pushes and updates it only after the gate
	// passes, so QA and the reviewer are told it is behind.
	PR int
	// Summary is the builder's latest summary; a fix round's report
	// replaces it, and the Outcome gives it back for afm to publish.
	Summary string
	// Published, when set, is the pull request text afm will publish from
	// a summary, with its own sections, which QA and the reviewer judge the
	// pull request's text by. Nil shows the summary itself.
	Published func(ctx context.Context, summary string) string
	// BuilderTurn, when set, is given each builder turn the gate ran, so
	// its session is recorded for later turns.
	BuilderTurn func(ctx context.Context, res runtime.Result)
	// FreshBuilder, when set, gives the builder's brief and the ticket's
	// text for a fix round that has no session to resume.
	FreshBuilder func(ctx context.Context) (brief, ticket string)
	// changed is the note of a change not yet given to the builder.
	changed string
}

// readArgs are args plus flags letting an agent's file tools read
// in.ReadDirs.
func readArgs(args []string, in Input) []string {
	out := slices.Clone(args)
	for _, d := range in.ReadDirs {
		out = append(out, "--add-dir", d)
	}
	return out
}

// Slots hands out a run's QA and reviewer agents, so a build waits while
// every one is busy. Take returns what gives the slot back.
type Slots interface {
	Take(ctx context.Context, key, role string) (func(), error)
}

// start starts an agent of the request's role inside one of its slots, given
// back when the turn ends.
func (g *Gate) start(ctx context.Context, in Input, req runtime.Request) (runtime.Result, error) {
	res, _, err := g.startCapped(ctx, in, req, 0)
	return res, err
}

// startCapped is start, stopping the agent once it has run for limit, not
// counting the wait for its slot, and saying so: capped is true only when
// the cap, and not ctx, ended it. A zero limit is no cap.
func (g *Gate) startCapped(ctx context.Context, in Input, req runtime.Request, limit time.Duration) (runtime.Result, bool, error) {
	if in.Slots != nil {
		release, err := in.Slots.Take(ctx, in.Key, req.Agent.Role)
		if err != nil {
			return runtime.Result{}, false, fmt.Errorf("wait for %s: %w", req.Agent.Role, err)
		}
		defer release()
	}
	if limit <= 0 {
		res, err := g.agent.Start(ctx, req)
		return res, false, err //nolint:wrapcheck // callers wrap with which agent it was
	}
	capCtx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	res, err := g.agent.Start(capCtx, req)
	if err != nil && ctx.Err() == nil && errors.Is(capCtx.Err(), context.DeadlineExceeded) {
		return runtime.Result{}, true, nil
	}
	return res, false, err //nolint:wrapcheck // callers wrap with which agent it was
}

// Outcome is how the gate ended. Rounds counts fix rounds the builder was
// given. A stalled outcome holds the failed checks, or the QA or review
// findings still open. CIStep is the criteria QA left for the CI step,
// which afm checks once the pull request's CI finishes. Waiting, when set,
// is the open ticket requests the ticket waits on instead of passing or
// stalling, and Aside the must-fix findings on their criteria. Incomplete,
// when set, is what the pack's review gate could not run, which holds the
// ticket for the operator rather than passing it.
type Outcome struct {
	Passed     bool
	Rounds     int
	QAFindings []Finding
	Findings   []Finding
	Failed     []CheckResult
	CIStep     []CIStep
	Waiting    []Requested
	Aside      []Finding
	Incomplete string
	// Suggested are the held items matching no gate_may_skip or
	// gate_must_run entry, each with the entry that would have skipped it.
	Suggested []SkipSuggestion
	// Summary is the builder's latest summary, which afm publishes.
	Summary string
}

// ToolingNotes are the review's notes on tooling changes the criteria do not
// name but the gate allowed, for the pull request to say which rule decided.
func (o Outcome) ToolingNotes() []Finding {
	var notes []Finding
	for _, f := range o.Findings {
		if f.Severity == ShouldFix && strings.HasPrefix(f.Summary, toolingAllowed) {
			notes = append(notes, f)
		}
	}
	return notes
}

// New checks cfg and returns a gate.
func New(agent Agent, cfg Config) (*Gate, error) {
	if len(cfg.Checks)+len(cfg.StackChecks) == 0 {
		return nil, errors.New("review: at least one check is required")
	}
	for _, c := range slices.Concat(cfg.Checks, cfg.StackChecks) {
		if c.Name == "" || c.Command == "" {
			return nil, fmt.Errorf("review: check %+v needs a name and a command", c)
		}
	}
	if len(cfg.StackChecks) > 0 && cfg.InStack == nil {
		return nil, errors.New("review: in-stack checks need a stack to run in")
	}
	if cfg.MaxRounds < 0 {
		return nil, fmt.Errorf("review: %d fix rounds is not a number of rounds", cfg.MaxRounds)
	}
	if cfg.CheckTimeout <= 0 {
		return nil, errors.New("review: a check timeout is required")
	}
	if cfg.TestCommand != "" {
		if _, err := testcmd.Parse(cfg.TestCommand); err != nil {
			return nil, fmt.Errorf("review: %w", err)
		}
	}
	cfg.QABrief = cmp.Or(cfg.QABrief, qaBrief)
	cfg.ReviewerBrief = cmp.Or(cfg.ReviewerBrief, reviewerBrief)
	if cfg.GateSkill != "" {
		cfg.ReviewerBrief = gateBrief
	}
	g := &Gate{agent: agent, cfg: cfg}
	g.SetLimits(cfg.MaxRounds, cfg.CheckTimeout)
	return g, nil
}

// previous is what the last round found, so this round's QA and reviewer
// re-check it rather than starting over.
type previous struct {
	qa, review []Finding
}

// Run takes the branch through checks, QA and review until it passes or the
// builder has had MaxRounds fix rounds. An error means the gate itself could
// not finish (an agent failed, or QA or the reviewer gave no findings); a
// stalled branch is an Outcome, not an error.
func (g *Gate) Run(ctx context.Context, in Input) (Outcome, error) {
	var prev previous
	// Rounds count from 0 in every run, as after a CI fix round, so each
	// recorded round says which run it was in.
	started := time.Now().UTC()
	for round := 0; ; round++ {
		out, next, fix, err := g.round(ctx, &in, started, round, prev)
		if err != nil || fix == "" {
			out.Summary = in.Summary
			return out, err
		}
		summary, err := g.fix(ctx, &in, takeChanged(&in)+fix)
		if err != nil {
			return Outcome{Rounds: round, Summary: in.Summary}, err
		}
		in.Summary = cmp.Or(summary, in.Summary)
		prev = next
	}
}

// round runs the checks, then QA if they pass, then the review if QA passes.
// It returns the builder's fix prompt and what the next round re-checks, or
// no prompt when the branch passed or this was the last round.
func (g *Gate) round(ctx context.Context, in *Input, started time.Time, round int, prev previous) (Outcome, previous, string, error) {
	// At or past: the rounds may have been cut while this build ran.
	last := round >= g.maxRounds()
	failed, ran, err := g.checksOnHost(ctx, *in)
	if err != nil {
		return Outcome{Rounds: round}, prev, "", err
	}
	if len(failed) > 0 {
		// Still only host-side after its reruns: the builder can fix
		// nothing, so it stalls for afm to retry, without a fix round.
		if last || hostOnly(failed) {
			return Outcome{Rounds: round, Failed: failed}, prev, "", nil
		}
		return Outcome{}, prev, checksPrompt(ownFailures(failed)), nil
	}
	if in.ChecksPassed != nil {
		in.ChecksPassed(ctx)
	}
	rr := reviewRound{started: started, round: round, last: last, prev: prev, reqs: in.requested(ctx), ran: ran}
	reread(ctx, in)
	if g.withQA() {
		return g.together(ctx, in, rr)
	}
	q, err := g.qaStep(ctx, *in, rr)
	if err != nil {
		return Outcome{Rounds: round}, prev, "", err
	}
	if open := openFindings(q.kept); len(open) > 0 {
		// The builder cannot fix QA editing the worktree, so that fails QA
		// without a fix round.
		if last || q.edited {
			return Outcome{Rounds: round, QAFindings: q.findings}, prev, "", nil
		}
		return Outcome{}, previous{qa: q.findings, review: prev.review}, qaFixPrompt(open), nil
	}
	reread(ctx, in)
	v, err := g.reviewStep(ctx, *in, rr)
	if err != nil {
		return Outcome{Rounds: round}, prev, "", err
	}
	kept, aside, waits := setAside(v.findings, rr.reqs)
	open := openFindings(kept)
	out := Outcome{Rounds: round, QAFindings: q.findings, Findings: v.findings, CIStep: q.ciStep, Suggested: v.suggested}
	if len(open) == 0 {
		return settled(out, v.incomplete, append(q.aside, aside...), mergeWaits(q.waits, waits)), prev, "", nil
	}
	if last {
		return out, prev, "", nil
	}
	return Outcome{}, previous{review: v.findings}, findingsPrompt(open), nil
}

// maxBaseMerges is how many times one round's checks are run again after
// a base merge, so a base that keeps moving cannot hold the gate forever.
const maxBaseMerges = 3

// checksOnBase runs the checks with the base's newest commit merged in
// first, and runs them again after merging a base that moved while they
// failed, up to maxBaseMerges times. What still fails is the builder's.
func (g *Gate) checksOnBase(ctx context.Context, in Input) ([]CheckResult, []gatenotes.Ran, error) {
	if _, err := in.mergeBase(ctx); err != nil {
		return nil, nil, err
	}
	failed, ran := g.runChecks(ctx, in)
	for n := 0; len(failed) > 0 && n < maxBaseMerges; n++ {
		merged, err := in.mergeBase(ctx)
		if err != nil || !merged {
			return failed, ran, err
		}
		failed, ran = g.runChecks(ctx, in)
	}
	return failed, ran, nil
}

// checksOnHost is checksOnBase, run again up to maxHostReruns times while
// every failure is host-side: a check that timed out or was
// killed is run again, not sent to the builder. A round with any failure
// of the builder's own goes to the builder at once; its host-side ones run
// again in the next round anyway.
func (g *Gate) checksOnHost(ctx context.Context, in Input) ([]CheckResult, []gatenotes.Ran, error) {
	failed, ran, err := g.checksOnBase(ctx, in)
	for n := 0; err == nil && hostOnly(failed) && n < maxHostReruns; n++ {
		failed, ran, err = g.checksOnBase(ctx, in)
	}
	return failed, ran, err
}

func (in Input) mergeBase(ctx context.Context) (bool, error) {
	if in.MergeBase == nil {
		return false, nil
	}
	merged, err := in.MergeBase(ctx)
	if err != nil {
		return false, fmt.Errorf("review %s: merge the base before the checks: %w", in.Key, err)
	}
	return merged, nil
}

// settled is how a round with nothing left to fix ends: held for the
// operator when the review could not run what it needed, as nothing the
// builder could fix, waiting when findings were set aside under open ticket
// requests, and passed otherwise.
func settled(out Outcome, incomplete string, aside []Finding, waits []Requested) Outcome {
	switch {
	case incomplete != "":
		out.Incomplete = incomplete
	case len(aside) > 0:
		out.Waiting, out.Aside = waits, aside
	default:
		out.Passed = true
	}
	return out
}

// fix resumes the builder's own session, so it fixes with its context
// intact, or starts a new builder when none was recorded, and returns the
// summary its report gave, if any. The session it ran in is the one later
// rounds resume.
func (g *Gate) fix(ctx context.Context, in *Input, prompt string) (string, error) {
	req := runtime.Request{Dir: in.Dir, SessionID: in.BuilderSession, Prompt: prompt, Args: readArgs(g.cfg.BuilderArgs, *in),
		Agent: runtime.BuilderFor(in.Key)}
	turn := g.agent.Resume
	if in.BuilderSession == "" {
		turn, req = g.agent.Start, freshBuilder(ctx, *in, req)
	}
	res, err := turn(ctx, req)
	// A turn that failed, such as at its time cap, still has its session.
	if res.SessionID != "" {
		in.BuilderSession = res.SessionID
		if in.BuilderTurn != nil {
			in.BuilderTurn(ctx, res)
		}
	}
	if err != nil {
		return "", fmt.Errorf("review %s: builder fix round: %w", in.Key, err)
	}
	if res.Report == nil {
		return "", nil
	}
	return strings.TrimSpace(res.Report.Summary), nil
}

// freshBuilder is req for a builder that has not seen the ticket: the fix
// prompt after what the ticket is and where its work is.
func freshBuilder(ctx context.Context, in Input, req runtime.Request) runtime.Request {
	ticket := fmt.Sprintf("Ticket %s\n\n## Acceptance criteria\n\n%s", in.Key, in.Criteria)
	if in.FreshBuilder != nil {
		req.Brief, ticket = in.FreshBuilder(ctx)
	}
	req.Prompt = "You are taking over this ticket from a builder whose session was not recorded. " +
		"Its work is on the branch in this worktree: build on it.\n\n" + ticket + "\n\n" + req.Prompt
	return req
}

// qa starts a fresh QA agent in the worktree, which checks the branch
// against the criteria in the ticket's sandbox, and the criteria it left for
// the CI step. A QA run that changed the worktree is undone and answers with
// one finding naming what it changed.
func (g *Gate) qa(ctx context.Context, in Input, prev []Finding, reqs []Requested) ([]Finding, []CIStep, bool, error) {
	before, err := takeSnapshot(ctx, in.Dir)
	if err != nil {
		return nil, nil, false, fmt.Errorf("review %s: before QA: %w", in.Key, err)
	}
	// QA runs under its hub name, so afm's hooks run in its session and it
	// has the hub's tools: the pack's test-command hook and stack_test.
	waivers := in.waivers(ctx)
	req := runtime.Request{Dir: in.Dir, Brief: g.cfg.QABrief, Prompt: qaPrompt(in, g.cfg.Checks, g.cfg.StackChecks, g.cfg.TestCommand, prev) + g.localNote(ctx, in) + publishNote(ctx, in) + requestedNote(reqs) + waiversNote(waivers), Args: readArgs(g.cfg.QAArgs, in),
		Env: in.Env, Agent: runtime.QAFor(in.Key)}
	res, err := g.start(ctx, in, req)
	if err != nil {
		// A QA run that timed out or crashed may still have edited, and a
		// stall keeps the worktree in its recovery ref, so undo first. The
		// undo outlives a cancelled ctx for the same reason.
		if _, undoErr := qaChanges(context.WithoutCancel(ctx), in.Dir, before); undoErr != nil {
			return nil, nil, false, fmt.Errorf("review %s: QA: %w (and undoing its changes: %w)", in.Key, err, undoErr)
		}
		return nil, nil, false, fmt.Errorf("review %s: QA: %w", in.Key, err)
	}
	changed, err := qaChanges(ctx, in.Dir, before)
	if err != nil {
		return nil, nil, false, fmt.Errorf("review %s: after QA: %w", in.Key, err)
	}
	if len(changed) > 0 {
		return []Finding{{Severity: MustFix, File: changed[0], Summary: "QA changed the worktree, which it must not do; afm undid it: " +
			strings.Join(changed, ", ")}}, nil, true, nil
	}
	qa, err := ParseQA(res.Text)
	if err != nil {
		return nil, nil, false, fmt.Errorf("review %s: %w", in.Key, err)
	}
	return Waive(qa.Findings, waivers), qa.CIStep, false, nil
}

// waivers reads the ticket's waivers now: a person may waive a finding
// between rounds.
func (in Input) waivers(ctx context.Context) []Waiver {
	if in.Waivers == nil {
		return nil
	}
	return in.Waivers(ctx)
}

// review starts a fresh reviewer, told about the previous round's findings so
// it re-checks them rather than starting over. With a gate skill it runs
// that skill, with the ticket's sandbox environment as the checks have, and
// also gives back the skill's marker line and what it could not run.
func (g *Gate) review(ctx context.Context, in Input, rr reviewRound) (gateVerdict, error) {
	prev, reqs := rr.prev.review, rr.reqs
	prompt, args := reviewPrompt(in, g.cfg.Checks, g.cfg.StackChecks, prev), g.cfg.ReviewerArgs
	if g.cfg.GateSkill != "" {
		s, err := g.skillRun(ctx, in, rr.ran)
		if err != nil {
			return gateVerdict{}, err
		}
		prompt, args = gatePrompt(s.line, cmp.Or(g.cfg.GateBase, in.Base), in, prev)+s.notesNote(), s.args
		if g.cfg.StackTest {
			prompt += stackTestNote
		}
	}
	// The reviewer runs under its hub name, so afm's hooks run in its
	// session: the reviewer hook decides each shell command a gate skill
	// runs, which Claude Code's dontAsk mode would otherwise refuse.
	waivers := in.waivers(ctx)
	req := runtime.Request{Dir: in.Dir, Brief: g.cfg.ReviewerBrief, Prompt: prompt + publishNote(ctx, in) + requestedNote(reqs) + waiversNote(waivers), Args: args,
		Env: in.Env, Agent: runtime.ReviewerFor(in.Key)}
	began := time.Now()
	res, capped, err := g.startCapped(ctx, in, req, g.gateCap())
	if capped {
		return gateVerdict{incomplete: g.pastCap(ctx, in, rr, began)}, nil
	}
	if err != nil {
		return gateVerdict{}, fmt.Errorf("review %s: reviewer: %w", in.Key, err)
	}
	v, err := g.parseReview(res.Text, in.Allowed, g.passedOnHead(ctx, in, rr.ran))
	if err != nil {
		return gateVerdict{}, fmt.Errorf("review %s: %w", in.Key, err)
	}
	changed, err := changedFiles(ctx, in.Dir, in.Base)
	if err != nil {
		return gateVerdict{}, fmt.Errorf("review %s: tooling changes: %w", in.Key, err)
	}
	changes, err := toolingChanges(ctx, in.Dir, in.Base, changed)
	if err != nil {
		return gateVerdict{}, fmt.Errorf("review %s: tooling changes: %w", in.Key, err)
	}
	names, err := ticketCodeNames(ctx, in.Dir, in.Base)
	if err != nil {
		return gateVerdict{}, fmt.Errorf("review %s: tooling changes: %w", in.Key, err)
	}
	v.findings = append(v.findings, toolingFindings(changes, in.Criteria, makeTargets(slices.Concat(g.cfg.Checks, g.cfg.StackChecks)), names)...)
	v.findings = append(v.findings, outputFindings(changed, in.Criteria)...)
	v.findings = Waive(v.findings, waivers)
	return v, nil
}

// parseReview reads the reviewer's findings, and the gate skill's marker
// and what it could not run when there is one, less what the pack or
// allowed lets it skip.
func (g *Gate) parseReview(text string, allowed []Allowance, passed []gatenotes.Check) (gateVerdict, error) {
	if g.cfg.GateSkill != "" {
		v, err := parseGate(text)
		return sortNotRun(v, g.cfg.GateMaySkip, g.cfg.GateMustRun, allowed, passed), err
	}
	findings, err := ParseFindings(text)
	return gateVerdict{findings: findings}, err
}

// passedOnHead are the checks in ran that passed on the commit under
// review, or none when it cannot be read, so no item is dropped for them.
func (g *Gate) passedOnHead(ctx context.Context, in Input, ran []gatenotes.Ran) []gatenotes.Check {
	if g.cfg.GateSkill == "" {
		return nil
	}
	head, err := git(ctx, in.Dir, "rev-parse", "HEAD")
	if err != nil {
		return nil
	}
	return passedOn(ran, strings.TrimSpace(head))
}

func openFindings(fs []Finding) []Finding {
	var open []Finding
	for _, f := range fs {
		if f.Severity == MustFix {
			open = append(open, f)
		}
	}
	return open
}
