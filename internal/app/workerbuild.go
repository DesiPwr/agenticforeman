package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/claudecli"
	"github.com/DesiPwr/agenticforeman/internal/fleet"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/link"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/worker"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// workerBuilder builds the tickets the conductor grants this worker:
// each in a worktree of the repo's warm clone, started from the
// ticket's branch as last pushed, so a ticket taken back from another
// machine resumes from its work, or else from its base. The builder is
// the operator's own Claude Code login on this machine; afm commits what
// it changed and pushes the branch through the one path afm pushes by.
type workerBuilder struct {
	repos []link.Repo
	warm  string // the warm clones' folder
	trees string // where the tickets' worktrees go
	rt    runtime.Runtime
	log   *slog.Logger
}

// newWorkerBuilder is the builder of a worker started with o in home,
// running its builders on rt, or on Claude Code when rt is nil.
func newWorkerBuilder(warm, home string, repos []link.Repo, rt runtime.Runtime, log *slog.Logger) (*workerBuilder, error) {
	if rt == nil {
		// Edits only: afm itself commits and pushes the builder's work.
		d := api.DefaultSettings()
		r, err := claudecli.New(claudecli.Config{TimeCap: time.Duration(d.TurnTimeout), UsageMax: d.UsageMax,
			ExtraArgs: []string{"--permission-mode", "acceptEdits"}})
		if err != nil {
			return nil, fmt.Errorf("start this worker's builder: %w", err)
		}
		rt = r
	}
	return &workerBuilder{repos: repos, warm: warm, trees: filepath.Join(home, ".afm", "builds"), rt: rt, log: log}, nil
}

// builds are this worker's builds under gate, asking desk for work.
func (w *workerBuilder) builds(machine string, slots int, desk fleet.WorkDesk, gate fleet.Gate) *fleet.Builds {
	var names []string
	for _, r := range w.repos {
		names = append(names, r.Name)
	}
	return fleet.NewBuilds(fleet.BuildsConfig{
		Machine: machine, Desk: desk, Gate: gate, Slots: max(slots, 1), Repos: names,
		Prepare: w.prepare, Build: w.build, Publish: publishBranch, Review: w.review, Log: w.log,
	})
}

// review runs the review gate alone in dir, on the ticket's branch as
// pushed, for a grant whose next step is its review: the run's
// checks, then QA and the reviewer on this machine's own login. No builder
// of the ticket runs here, so the gate has no fix rounds; each round's
// findings go to the conductor through record.
func (w *workerBuilder) review(ctx context.Context, dir string, g workerproto.WorkGrant,
	record func(ctx context.Context, kind, body string)) (fleet.ReviewOutcome, error) {
	head, err := headOf(ctx, dir)
	if err != nil {
		return fleet.ReviewOutcome{}, err
	}
	var checks []review.Check
	for _, c := range g.Checks {
		if !c.Local {
			checks = append(checks, review.Check{Name: c.Name, Command: c.Command})
		}
	}
	if len(checks) == 0 {
		// As on a worker that runs a whole ticket: no checks, nothing to gate.
		return fleet.ReviewOutcome{Head: head, Passed: true, Why: "reviewed: the run has no checks"}, nil
	}
	gate, err := review.New(w.rt, review.Config{Checks: checks, CheckTimeout: cmp.Or(g.Gate.CheckTimeout, 30*time.Minute),
		Record: func(ctx context.Context, _, kind, body string) { record(ctx, kind, body) }})
	if err != nil {
		return fleet.ReviewOutcome{}, fmt.Errorf("start the review gate: %w", err)
	}
	out, err := gate.Run(ctx, review.Input{Key: g.Ticket.Key, Criteria: criteriaList(g.Ticket.Criteria), Dir: dir,
		Base: "origin/" + g.Plan.Base, Waivers: worker.GateWaivers(g.Gate.Waivers)})
	if err != nil {
		return fleet.ReviewOutcome{}, fmt.Errorf("review gate: %w", err)
	}
	if !out.Passed {
		return fleet.ReviewOutcome{Head: head, Why: worker.GateWhy(out)}, nil
	}
	return fleet.ReviewOutcome{Head: head, Passed: true, Why: "the review gate passed"}, nil
}

// publishBranch sends branch to origin as a plain fast-forward.
func publishBranch(ctx context.Context, dir, branch string) error {
	return github.Push(ctx, dir, "origin", branch) //nolint:wrapcheck // it names the branch
}

// prepare makes the ticket's worktree from the repo's warm clone.
func (w *workerBuilder) prepare(ctx context.Context, g workerproto.WorkGrant) (string, func(), error) {
	clone, err := w.clone(ctx, g.Plan.Repo)
	if err != nil {
		return "", nil, err
	}
	if err := gitOut(ctx, clone, "fetch", "--quiet", "origin"); err != nil {
		return "", nil, err
	}
	start := "origin/" + g.Plan.Base
	if gitOut(ctx, clone, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+g.Plan.Branch) == nil {
		start = "origin/" + g.Plan.Branch
	}
	dir := filepath.Join(w.trees, g.Lease)
	_ = gitOut(ctx, clone, "worktree", "prune")
	if err := gitOut(ctx, clone, "worktree", "add", "--quiet", "-B", g.Plan.Branch, dir, start); err != nil {
		return "", nil, err
	}
	remove := func() {
		if err := gitOut(context.WithoutCancel(ctx), clone, "worktree", "remove", "--force", dir); err != nil {
			w.log.Warn("remove a build's worktree", "dir", dir, "err", err)
		}
	}
	return dir, remove, nil
}

// clone is the warm clone of repo, cloned now when warming has not yet.
func (w *workerBuilder) clone(ctx context.Context, repo string) (string, error) {
	for _, r := range w.repos {
		if !strings.EqualFold(r.Name, repo) {
			continue
		}
		if !filepath.IsLocal(r.Name) {
			return "", fmt.Errorf("repo name %q would leave the warm-up folder", r.Name)
		}
		return w.cloneOf(ctx, r)
	}
	return "", fmt.Errorf("this machine does not serve %s", repo)
}

// cloneOf is r's warm clone, cloned now when warming has not yet. The
// warmer may be cloning it as the ticket arrives; link.CloneInto only ever
// puts a whole clone in the folder, so the two never share a half-made one.
func (w *workerBuilder) cloneOf(ctx context.Context, r link.Repo) (string, error) {
	dir := filepath.Join(w.warm, r.Name)
	if err := link.CloneInto(ctx, r.Remote, dir); err != nil {
		return "", fmt.Errorf("the warm clone of %s: %w", r.Name, err)
	}
	return dir, nil
}

// build has the builder build the ticket in dir, then commits what it
// changed and gives the head. A builder that changed nothing failed, unless
// the branch holds earlier work: a ticket resumed with its code
// built needs its review or CI next, not new code, so its head stands as
// pushed, as the conductor goes on from earlier work to its checks.
func (w *workerBuilder) build(ctx context.Context, dir string, g workerproto.WorkGrant) (string, error) {
	before, err := headOf(ctx, dir)
	if err != nil {
		return "", err
	}
	earlier, err := hasEarlierWork(ctx, dir, g)
	if err != nil {
		return "", err
	}
	if err := pushedOutOfShape(ctx, dir, g); err != nil {
		return "", err
	}
	conflicts, err := mergeMovedBase(ctx, dir, g)
	if err != nil {
		return "", err
	}
	prompt := buildPrompt(g) + mergeNote(g, conflicts)
	if _, err := w.rt.Start(ctx, runtime.Request{Dir: dir, Brief: g.Brief, Prompt: prompt, Agent: runtime.BuilderFor(g.Ticket.Key)}); err != nil {
		return "", fmt.Errorf("the builder stopped: %w", err)
	}
	if err := checkResolved(ctx, dir, g, conflicts); err != nil {
		return "", err
	}
	if err := commitWork(ctx, dir, g); err != nil {
		return "", err
	}
	head, err := headOf(ctx, dir)
	if err != nil {
		return "", err
	}
	if head == before && !earlier {
		return "", errors.New("the builder changed nothing")
	}
	return head, nil
}

// commitWork commits what the builder changed in dir, in the grant's
// commit shape; during a base merge the commit is the merge commit.
func commitWork(ctx context.Context, dir string, g workerproto.WorkGrant) error {
	if err := gitOut(ctx, dir, "add", "--all"); err != nil {
		return err
	}
	if err := undoUnshaped(ctx, dir, g); err != nil {
		return err
	}
	if gitOut(ctx, dir, "diff", "--cached", "--quiet") == nil {
		return nil
	}
	subject, err := commitSubject(ctx, dir, g)
	if err != nil {
		return err
	}
	return gitOut(ctx, dir, "commit", "--quiet", "-m", subject)
}

// hasEarlierWork reports whether the branch in dir, as prepared, already
// holds commits its base does not: work an earlier build pushed.
func hasEarlierWork(ctx context.Context, dir string, g workerproto.WorkGrant) (bool, error) {
	ahead, err := gitLinesIn(ctx, dir, "rev-list", "origin/"+g.Plan.Base+"..HEAD", "--")
	if err != nil {
		return false, err
	}
	return len(ahead) > 0, nil
}

// buildPrompt is the builder's task: the ticket and its criteria.
func buildPrompt(g workerproto.WorkGrant) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Build ticket %s: %s.\n", g.Ticket.Key, g.Ticket.Title)
	if len(g.Ticket.Criteria) > 0 {
		b.WriteString("\nAcceptance criteria:\n")
		for _, c := range g.Ticket.Criteria {
			fmt.Fprintf(&b, "- %s\n", strings.TrimLeft(c, "-* "))
		}
	}
	b.WriteString("\nChange the files in this folder to meet them. Do not commit or publish: afm does that once you finish.\n")
	return b.String()
}

// criteriaList is a ticket's criteria as the review gate reads them.
func criteriaList(items []string) string {
	var b strings.Builder
	for _, c := range items {
		fmt.Fprintf(&b, "* %s\n", strings.TrimLeft(c, "-* "))
	}
	return b.String()
}

// headOf is dir's HEAD commit.
func headOf(ctx context.Context, dir string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "HEAD")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("read the head of %s: %w", dir, err)
	}
	return strings.TrimSpace(string(out)), nil
}
