package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/checkoutput"
	"github.com/DesiPwr/agenticforeman/internal/checkrun"
	"github.com/DesiPwr/agenticforeman/internal/conductor"
	"github.com/DesiPwr/agenticforeman/internal/fleet"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// job is one granted ticket's work on this machine.
type job struct {
	w       *Worker
	g       workerproto.WorkGrant
	a       *agents
	remote  remoteStore
	dir     string
	session string
	head    string // the commit last pushed
	pushes  int
	// gated is set once the review gate here passed the work, so a commit
	// rewrite after it must keep the files it passed.
	gated bool
	// mgr and sb are the ticket's sandbox when its repo has a stack.
	mgr *sandbox.Manager
	sb  sandbox.Sandbox
	// argsErr is why this machine will not run the grant's agents.
	argsErr error

	mu   sync.Mutex
	lost error // set once the conductor refused the lease
}

// handle does one grant's work and reports its result. Once the conductor
// takes the lease back nothing more is sent for it.
func (w *Worker) handle(ctx context.Context, g workerproto.WorkGrant) {
	res, lost := w.work(ctx, g)
	log := w.log.With("ticket", g.Ticket.Key, "task", g.Task)
	if lost != nil {
		log.Warn("the conductor took the ticket back, so its work here stops", "why", lost)
		return
	}
	if err := w.c.Result(context.WithoutCancel(ctx), &res); err != nil {
		log.Warn("report the ticket's result", "err", err)
		return
	}
	log.Info("reported the ticket's result", "outcome", res.Outcome)
}

// work does one grant's work and gives its result, or why the conductor
// took the lease back.
func (w *Worker) work(ctx context.Context, g workerproto.WorkGrant) (workerproto.Result, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	j := &job{w: w, g: g}
	// The first refusal of the lease, wherever it is heard, stops the work.
	lost := func(err error) {
		if errors.Is(err, ErrLease) {
			j.lose(err)
			cancel()
		}
	}
	j.remote = remoteStore{c: w.c, lease: g.Lease, ticket: g.Ticket.Key, lost: lost}
	j.a = &agents{rt: w.cfg.Runtime, c: w.c, g: g, hub: w.cfg.Hub, hooks: w.cfg.Hooks, erred: lost}
	if w.cfg.Args != nil {
		j.a.args, j.argsErr = w.cfg.Args(g)
	}
	log := w.log.With("ticket", g.Ticket.Key, "task", g.Task)
	log.Info("granted a ticket")
	res := j.do(ctx)
	if lost := j.lostLease(); lost != nil {
		return res, lost
	}
	if w.cfg.Discard {
		j.discard(res)
	}
	res.Lease, res.Ticket, res.Branch = g.Lease, g.Ticket.Key, g.Plan.Branch
	return res, nil
}

// root is the ticket's folder here.
func (j *job) root() string {
	return filepath.Join(j.w.cfg.Home, "work", j.g.Ticket.Key+"-"+shortLease(j.g.Lease))
}

// discard removes the ticket's folder once its work ended done.
func (j *job) discard(res workerproto.Result) {
	if _, err := os.Stat(j.root()); err != nil {
		return // refused before anything was made
	}
	if res.Outcome != workerproto.OutcomeDone {
		j.w.log.Warn("the ticket's work is kept here", "ticket", j.g.Ticket.Key, "dir", j.root())
		return
	}
	if err := os.RemoveAll(j.root()); err != nil {
		j.w.log.Warn("remove the ticket's folder", "ticket", j.g.Ticket.Key, "err", err)
	}
}

func (j *job) lose(err error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.lost == nil {
		j.lost = err
	}
}

func (j *job) lostLease() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.lost
}

// failed is a result saying why the work could not go on.
func (j *job) failed(err error) workerproto.Result {
	if errors.Is(err, ErrLease) {
		j.lose(err)
	}
	outcome := workerproto.OutcomeFailed
	if errors.Is(err, fleet.ErrHeld) {
		outcome = workerproto.OutcomeHeld
	}
	return workerproto.Result{Outcome: outcome, Head: j.head, Why: err.Error()}
}

// do does the grant's task and says how it ended.
func (j *job) do(ctx context.Context) workerproto.Result {
	defer j.teardown(ctx)
	if j.argsErr != nil {
		return workerproto.Result{Outcome: workerproto.OutcomeRefused, Why: j.argsErr.Error()}
	}
	if why := j.stackRefusal(ctx); why != "" {
		return workerproto.Result{Outcome: workerproto.OutcomeRefused, Why: why}
	}
	if err := j.prepare(ctx); err != nil {
		return j.failed(err)
	}
	stop, err := j.checks(ctx)
	if err != nil {
		return j.failed(err)
	}
	defer stop()
	summary := "reviewed on " + j.w.cfg.Machine
	if j.g.Task != workerproto.TaskReview {
		var res *workerproto.Result
		if summary, res = j.buildTurns(ctx); res != nil {
			return *res
		}
	}
	if j.g.Gate.Here {
		if res := j.gate(ctx); res != nil {
			return *res
		}
		j.gated = true
		if err := j.push(ctx, j.pushes+1); err != nil {
			return j.failed(err)
		}
	}
	return workerproto.Result{Outcome: workerproto.OutcomeDone, Head: j.head, Why: summary}
}

// prepare clones the grant's remote into a worktree of the ticket's own
// and checks out its branch: the remote's when it has one, else new from
// the base. A repo with a stack has it brought up for the ticket there.
func (j *job) prepare(ctx context.Context) error {
	root := j.root()
	if err := os.MkdirAll(root, 0o750); err != nil {
		return fmt.Errorf("make the worktree's folder: %w", err)
	}
	if j.g.Stack != nil {
		if err := j.prepareStack(ctx, root); err != nil {
			return err
		}
	} else if err := j.checkout(ctx, filepath.Join(root, "repo")); err != nil {
		return err
	}
	// The gate compares the branch with the base by its local name.
	base := j.g.Plan.Base
	if _, err := git(ctx, j.dir, "branch", "--force", base, "origin/"+base); err != nil {
		return err
	}
	head, err := git(ctx, j.dir, "rev-parse", "HEAD")
	j.head = head
	return err
}

// checkout clones the remote to dir on the ticket's branch.
func (j *job) checkout(ctx context.Context, dir string) error {
	j.dir = dir
	if _, err := git(ctx, filepath.Dir(j.dir), "clone", "--quiet", j.g.Remote, j.dir); err != nil {
		return err
	}
	branch, base := j.g.Plan.Branch, j.g.Plan.Base
	if _, err := git(ctx, j.dir, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+branch); err == nil {
		_, err = git(ctx, j.dir, "checkout", "--quiet", "-B", branch, "origin/"+branch)
		if err != nil {
			return err
		}
	} else if _, err := git(ctx, j.dir, "checkout", "--quiet", "-b", branch, "origin/"+base); err != nil {
		return err
	}
	return nil
}

func shortLease(l string) string {
	if len(l) > 8 {
		return l[:8]
	}
	return l
}

// checks records the ticket's checks on the conductor, with this machine's
// worktree, and runs the ticket's check runner here until stop.
func (j *job) checks(ctx context.Context) (func(), error) {
	set := checkrun.Set{Dir: j.dir, Timeout: j.g.Gate.CheckTimeout}
	if set.Timeout <= 0 {
		set.Timeout = 30 * time.Minute
	}
	for _, c := range j.g.Checks {
		set.Checks = append(set.Checks, checkrun.Check{Name: c.Name, Command: c.Command, Local: c.Local})
	}
	body, err := json.Marshal(set)
	if err != nil {
		return nil, fmt.Errorf("encode the ticket's checks: %w", err)
	}
	if _, err := j.remote.AppendEvent(ctx, eventOf(checkrun.EventChecks, string(body))); err != nil {
		return nil, fmt.Errorf("record the ticket's checks: %w", err)
	}
	r, err := checkrun.New(ctx, j.remote, j.checkConfig())
	if err != nil {
		return nil, err //nolint:wrapcheck // checkrun says what failed
	}
	rctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() { r.Run(rctx) })
	return func() {
		cancel()
		wg.Wait()
	}, nil
}

// checkConfig is the ticket's check runner's setup here.
func (j *job) checkConfig() checkrun.Config {
	// A run_check's in-stack check waits for room here in the conductor's
	// check queue, as the gate's do.
	admit := conductorQueue{c: j.w.c, lease: j.g.Lease, repo: j.g.Plan.Repo}
	return checkrun.Config{RunID: j.g.Run, Log: j.w.log, Poll: j.w.cfg.Poll / 5, Admit: admit}
}

// buildTurns runs the builder until it reports done, pushing after every
// turn. A builder that reports blocked waits for its messages, such as the
// operator's answer to its question, and goes on with them. It returns the
// builder's summary, or the result that ends the work.
func (j *job) buildTurns(ctx context.Context) (string, *workerproto.Result) {
	req := runtime.Request{Dir: j.dir, Brief: j.g.Brief, Prompt: buildPrompt(j.g) + scheduler.StackBrief(j.sb), Agent: runtime.BuilderFor(j.g.Ticket.Key)}
	note, after, err := j.before(ctx)
	if err != nil {
		r := j.failed(err)
		return "", &r
	}
	req.Prompt += note
	res, err := j.a.Start(ctx, req)
	for turn := 1; ; turn++ {
		if err != nil {
			r := j.failed(fmt.Errorf("builder turn %d: %w", turn, err))
			return "", &r
		}
		j.session = res.SessionID
		if err := j.finish(ctx, turn, after); err != nil {
			r := j.failed(err)
			return "", &r
		}
		if err := j.push(ctx, turn); err != nil {
			r := j.failed(err)
			return "", &r
		}
		prompt, summary, end := j.next(ctx, res.Report, turn)
		if end != nil || prompt == "" {
			return summary, end
		}
		res, err = j.a.Resume(ctx, runtime.Request{Dir: j.dir, SessionID: j.session, Prompt: prompt, Agent: runtime.BuilderFor(j.g.Ticket.Key)})
	}
}

// before runs Before ahead of the builder's first turn, when set.
func (j *job) before(ctx context.Context) (string, func(context.Context) error, error) {
	if j.w.cfg.Before == nil {
		return "", nil, nil
	}
	return j.w.cfg.Before(ctx, j.dir, j.g)
}

// finish runs what Before left for after the first turn, with the output of
// afm's checks put back first so it is not taken for the builder's work.
func (j *job) finish(ctx context.Context, turn int, after func(context.Context) error) error {
	if turn != 1 || after == nil {
		return nil
	}
	if err := j.putBack(ctx); err != nil {
		return err
	}
	return after(ctx)
}

// next reads a builder turn's report: the prompt for its next turn, or its
// summary once it is done, or the result that ends the work. A builder
// that reports done with work left uncommitted is sent back to commit it,
// since afm never commits for it.
func (j *job) next(ctx context.Context, rep *runtime.Report, turn int) (prompt, summary string, end *workerproto.Result) {
	var left []string
	if rep != nil && rep.Status == "done" {
		var err error
		if left, err = j.uncommitted(ctx); err != nil {
			r := j.failed(err)
			return "", "", &r
		}
		if len(left) == 0 {
			return "", rep.Summary, nil
		}
	}
	switch {
	case turn >= j.w.cfg.MaxTurns:
		why := fmt.Sprintf("the builder did not report done in %d turns", turn)
		if len(left) > 0 {
			why = fmt.Sprintf("the builder left %s uncommitted after %d turns", strings.Join(left, ", "), turn)
		}
		return "", "", &workerproto.Result{Outcome: workerproto.OutcomeStalled, Head: j.head, Why: why}
	case len(left) > 0:
		return commitPrompt(left), "", nil
	case rep != nil && rep.Status == "blocked":
		msgs, err := j.messages(ctx)
		if err != nil {
			r := j.failed(err)
			return "", "", &r
		}
		return "Messages for you arrived while you were blocked:\n" + msgs + "\nCarry on with the ticket, and end with an afm-report block.", "", nil
	}
	return "End your turn with an afm-report block saying done or blocked, and why.", "", nil
}

// commitPrompt sends a builder back to commit what it left uncommitted:
// afm pushes only commits, so uncommitted work would never reach the pull
// request.
func commitPrompt(left []string) string {
	return "You reported done, but these files are not committed: " + strings.Join(left, ", ") +
		". afm pushes only your commits. Commit what is your work, in the commit shape your brief gives, " +
		"and remove what is not, then end with an afm-report block."
}

// buildPrompt is the builder's first prompt: the ticket and its criteria.
func buildPrompt(g workerproto.WorkGrant) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Build %s: %s\n\nAcceptance criteria:\n", g.Ticket.Key, g.Ticket.Title)
	for _, c := range g.Ticket.Criteria {
		fmt.Fprintf(&b, "* %s\n", c)
	}
	fmt.Fprintf(&b, "\nWork on branch %s from %s, commit as you go, and end with an afm-report block.\n", g.Plan.Branch, g.Plan.Base)
	return b.String()
}

// inboxCall is the hub call that reads the builder's unread messages.
const inboxCall = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"inbox","arguments":{}}}`

// messages waits for the builder's next messages on the conductor, read
// through the hub as the builder, so an answer reaches it here.
func (j *job) messages(ctx context.Context) (string, error) {
	t := time.NewTicker(j.w.cfg.Poll)
	defer t.Stop()
	for {
		out, err := j.w.c.Hub(ctx, j.g.Lease, hub.RoleBuilder, []byte(inboxCall))
		if err != nil {
			return "", fmt.Errorf("read the builder's messages: %w", err)
		}
		if text := inboxText(out); text != "" {
			return text, nil
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("wait for the builder's messages: %w", ctx.Err())
		case <-t.C:
		}
	}
}

// inboxText is the messages an inbox call's answer holds, "" for none.
func inboxText(answer []byte) string {
	var resp struct {
		Result hub.Result `json:"result"`
	}
	if json.Unmarshal(answer, &resp) != nil || resp.Result.IsError {
		return ""
	}
	text := strings.TrimSpace(resp.Result.Text())
	if text == "" || text == "[]" || text == "null" {
		return ""
	}
	return text
}

// push pushes what the builder committed, once the conductor says the
// machine still holds the ticket. afm never commits for the builder, as
// on the conductor: it puts back the output afm's checks left in the
// worktree, and what else is uncommitted stays out of the push.
func (j *job) push(ctx context.Context, turn int) error {
	if err := j.putBack(ctx); err != nil {
		return err
	}
	if err := j.holdCommits(ctx, j.gated); err != nil {
		return err
	}
	head, err := git(ctx, j.dir, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	// The head the worktree started from is the remote's already, so only
	// a new commit is pushed: a review elsewhere pushes nothing it did not
	// change.
	if head == j.head {
		return nil
	}
	if err := j.w.c.Push(ctx, &workerproto.PushRequest{Lease: j.g.Lease, Ticket: j.g.Ticket.Key, Branch: j.g.Plan.Branch}); err != nil {
		return fmt.Errorf("ask to push %s: %w", j.g.Plan.Branch, err)
	}
	if j.w.cfg.MayPublish != nil {
		if err := j.w.cfg.MayPublish(ctx, j.g.Lease); err != nil {
			return err
		}
	}
	// afm's one push path: a plain fast-forward, never forced.
	if err := github.Push(ctx, j.dir, "origin", j.g.Plan.Branch); err != nil {
		return fmt.Errorf("push %s: %w", j.g.Plan.Branch, err)
	}
	j.head, j.pushes = head, j.pushes+1
	body, err := json.Marshal(map[string]any{"branch": j.g.Plan.Branch, "head": head, "turn": turn})
	if err != nil {
		return fmt.Errorf("encode the push: %w", err)
	}
	_, err = j.remote.AppendEvent(ctx, eventOf(conductor.EventPushed, string(body)))
	return err
}

// putBack puts back the files afm's checks wrote that are still in the
// worktree as the checks left them, as the commit hook does on the
// conductor, so they are never taken for the builder's work.
func (j *job) putBack(ctx context.Context) error {
	written, err := checkoutput.Written(ctx, j.remote, j.g.Run, j.g.Ticket.Key)
	if err != nil {
		return err
	}
	found, err := checkoutput.Present(ctx, j.dir, written)
	if err != nil {
		return fmt.Errorf("read the worktree for check output: %w", err)
	}
	if err := checkoutput.Restore(ctx, j.dir, found); err != nil {
		return fmt.Errorf("put back %s: %w", checkoutput.Names(found), err)
	}
	return nil
}

// uncommitted are the paths the worktree holds uncommitted.
func (j *job) uncommitted(ctx context.Context) ([]string, error) {
	status, err := git(ctx, j.dir, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	var paths []string
	for line := range strings.SplitSeq(status, "\n") {
		if len(line) > 3 {
			paths = append(paths, line[3:])
		}
	}
	return paths, nil
}

// gate runs the review gate here: the run's checks, QA and the reviewer,
// with fix rounds when the builder's session is here. Its findings go to
// the conductor as the conductor's own gate records them. nil means it
// passed.
func (j *job) gate(ctx context.Context) *workerproto.Result {
	var checks []review.Check
	for _, c := range j.g.Checks {
		if !c.Local {
			checks = append(checks, review.Check{Name: c.Name, Command: c.Command})
		}
	}
	stackChecks, runner := j.stackChecks()
	if len(checks)+len(stackChecks) == 0 {
		return nil
	}
	rounds := j.g.Gate.MaxRounds
	session := j.session
	if session == "" {
		session = j.g.BuilderSession
	}
	if session == "" {
		rounds = 0 // no builder here to fix what the gate finds
	}
	timeout := j.g.Gate.CheckTimeout
	if timeout <= 0 {
		timeout = 30 * time.Minute
	}
	g, err := review.New(j.a, review.Config{QAArgs: j.a.args.QA, ReviewerArgs: j.a.args.Reviewer, Checks: checks, StackChecks: stackChecks, InStack: runner, MaxRounds: rounds, CheckTimeout: timeout,
		Record: func(ctx context.Context, _, kind, body string) {
			if _, err := j.remote.AppendEvent(ctx, eventOf(kind, body)); err != nil {
				j.w.log.Warn("record the gate's findings", "err", err)
			}
		},
		LastResult: func(ctx context.Context, key, name string) (checkrun.Result, bool) {
			res, ok, err := checkrun.Last(ctx, j.remote, j.g.Run, key, name)
			return res, ok && err == nil
		},
		Stack: stackNamer(j.remote, j.g.Run),
	})
	if err != nil {
		r := j.failed(fmt.Errorf("start the review gate: %w", err))
		return &r
	}
	out, err := g.Run(ctx, review.Input{Key: j.g.Ticket.Key, Criteria: criteria(j.g.Ticket.Criteria), Dir: j.dir,
		BuilderSession: session, Base: j.g.Plan.Base, Waivers: gateWaivers(j.g.Gate.Waivers)})
	if err != nil {
		r := j.failed(fmt.Errorf("review gate: %w", err))
		return &r
	}
	if out.Passed {
		return nil
	}
	return &workerproto.Result{Outcome: workerproto.OutcomeStalled, Head: j.head, Why: gateWhy(out)}
}

// gateWaivers gives the gate here the review findings a person waived on
// the ticket, as the conductor granted them; nil for none.
func gateWaivers(ws []workerproto.Waiver) func(context.Context) []review.Waiver {
	if len(ws) == 0 {
		return nil
	}
	out := make([]review.Waiver, len(ws))
	for i, w := range ws {
		out[i] = review.Waiver{File: w.File, Rule: w.Rule, Summary: w.Summary, Note: w.Note, By: w.By, Via: w.Via}
	}
	return func(context.Context) []review.Waiver { return out }
}

func criteria(items []string) string {
	var b strings.Builder
	for _, c := range items {
		fmt.Fprintf(&b, "* %s\n", c)
	}
	return b.String()
}

// gateWhy says why a gate did not pass.
func gateWhy(out review.Outcome) string {
	var parts []string
	for _, c := range out.Failed {
		parts = append(parts, "check "+c.Name+" failed")
	}
	for _, f := range append(out.QAFindings, out.Findings...) {
		parts = append(parts, f.Summary)
	}
	if out.Incomplete != "" {
		parts = append(parts, "the review could not run: "+out.Incomplete)
	}
	if len(parts) == 0 {
		return "the review gate did not pass"
	}
	return "the review gate did not pass: " + strings.Join(parts, "; ")
}

// git runs git in dir and returns its trimmed output.
func git(ctx context.Context, dir string, args ...string) (string, error) {
	//nolint:gosec // G204: git, with arguments this package writes, in the ticket's own worktree.
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}
