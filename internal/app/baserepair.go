package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/merge"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// EventBaseRepair records where afm's repair of a base branch an afm merge
// turned red stands: the diagnosis, the decision put to a person, the fix
// ticket once created and the end once the base is green. Each event holds
// the whole repair as a baseRepair, on the merged ticket in its run; the
// newest for a decision is where it stands.
const EventBaseRepair = "base_repair"

// What a person may choose for a red base, as baseRepair.Actions lists
// them in the order the decision offers them.
const (
	repairCreate = "create" // create the drafted fix ticket and build it first
	repairRevert = "revert" // revert the merge on GitHub
	repairLeave  = "leave"  // leave it to a person
	repairRerun  = "rerun"  // re-run the failed jobs once, as it looks flaky
)

// baseRepair is one repair: the base, the afm merge that turned it red
// (Merge, as "DEV-28 #8 as mh8", of Ticket's pull request PR in run RunID)
// and its failing checks; Draft is the fix ticket the architect drafted,
// or Requirement the one the failure contradicts, needing a product call.
// Fix is the fix ticket once created and FixRun the run building it;
// Outcome is what the answer did when it created none. Flaky is why the
// failure looks flaky, when it does, and Jobs the Actions jobs a re-run
// starts again.
type baseRepair struct {
	DecisionID  int64     `json:"decision_id"`
	Repo        string    `json:"repo"`
	Base        string    `json:"base"`
	Tip         string    `json:"tip"`
	Merge       string    `json:"merge"`
	Ticket      string    `json:"ticket"`
	PR          int       `json:"pr"`
	RunID       int64     `json:"run_id"`
	Failing     []string  `json:"failing"`
	Draft       *fixDraft `json:"draft,omitempty"`
	Requirement string    `json:"requirement,omitempty"`
	Actions     []string  `json:"actions"`
	Fix         string    `json:"fix,omitempty"`
	FixURL      string    `json:"fix_url,omitempty"`
	FixRun      int64     `json:"fix_run,omitempty"`
	Outcome     string    `json:"outcome,omitempty"`
	Flaky       string    `json:"flaky,omitempty"`
	Jobs        []int64   `json:"jobs,omitempty"`
	Ended       bool      `json:"ended,omitempty"`
	// Released is an operator's release of the repo's wait for the fix,
	// while the base stays red.
	Released *repairRelease `json:"released,omitempty"`
	// AutoRerun is why afm re-ran the failed jobs once by itself, with no
	// decision yet: no failing test's package was changed by the merge
	//. DecisionID stays zero until the re-run fails too.
	AutoRerun string `json:"auto_rerun,omitempty"`
}

// fixDraft is the fix ticket the architect drafted.
type fixDraft struct {
	Summary  string   `json:"summary"`
	Context  string   `json:"context"`
	Criteria []string `json:"criteria"`
}

func (r baseRepair) on(w watchedBase) bool {
	return strings.EqualFold(r.Repo, w.Repo) && r.Base == w.Base
}

// red is the base gone red, as people read it.
func (r baseRepair) red() string {
	return fmt.Sprintf("%s of %s is red after afm merged %s: CI failed on %s (%s)", r.Base, r.Repo, r.Merge, shortSHA(r.Tip),
		strings.Join(r.Failing, ", "))
}

// shortSHA is a commit as people read it.
func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// repairEvents are the store reads repairs are found by. *store.Store is one.
type repairEvents interface {
	AllRuns(ctx context.Context) ([]store.Run, error)
	ListKindEvents(ctx context.Context, runID int64, kinds ...string) ([]store.Event, error)
}

// readRepairs are every repair afm recorded, in any run, each as it now
// stands, oldest first.
func readRepairs(ctx context.Context, st repairEvents) ([]baseRepair, error) {
	runs, err := st.AllRuns(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store says what it was doing
	}
	var out []baseRepair
	for _, r := range runs {
		evs, err := st.ListKindEvents(ctx, r.ID, EventBaseRepair)
		if err != nil {
			return nil, err //nolint:wrapcheck // as above
		}
		for _, e := range evs {
			var rep baseRepair
			if json.Unmarshal([]byte(e.Body), &rep) != nil {
				continue
			}
			if i := slices.IndexFunc(out, func(o baseRepair) bool { return sameRepair(o, rep) }); i >= 0 {
				out[i] = rep
				continue
			}
			out = append(out, rep)
		}
	}
	return out, nil
}

// openRepair is the repair of w under way, if any.
func openRepair(reps []baseRepair, w watchedBase) (baseRepair, bool) {
	i := slices.IndexFunc(reps, func(r baseRepair) bool { return !r.Ended && r.on(w) })
	if i < 0 {
		return baseRepair{}, false
	}
	return reps[i], true
}

// record keeps where rep stands now.
func (b *backend) record(ctx context.Context, rep baseRepair) error {
	body, err := json.Marshal(rep)
	if err != nil {
		return fmt.Errorf("record the repair of %s: %w", rep.Repo, err)
	}
	return b.event(ctx, rep.RunID, EventBaseRepair, rep.Ticket, string(body))
}

// repairBases is the sweep's repair of the bases afm merged into: a base an
// afm merge turned red is diagnosed and put to a person once, an answer
// given outside afm is applied, and a repair ends once its base is green.
// A failure is logged and the next sweep tries again.
func (b *backend) repairBases(ctx context.Context) {
	if b.cfg.PRs == nil {
		return
	}
	runs, err := b.st.AllRuns(ctx)
	if err != nil {
		b.cfg.Log.Warn("list the runs for the bases to repair", "err", err)
		return
	}
	reps, err := readRepairs(ctx, b.st)
	if err != nil {
		b.cfg.Log.Warn("read afm's repairs of red bases", "err", err)
		return
	}
	for _, w := range b.watchedBases(ctx, runs) {
		if err := b.repairBase(ctx, w, reps); err != nil {
			b.cfg.Log.Warn("repair a red base", "repo", w.Repo, "base", w.Base, "err", err)
		}
	}
}

// failedLogReader reads the failed checks on a commit with their logs.
// *github.Client is one.
type failedLogReader interface {
	FailedLogs(ctx context.Context, sha string) ([]github.FailedCheck, error)
}

func (b *backend) repairBase(ctx context.Context, w watchedBase, reps []baseRepair) error {
	prs, err := b.cfg.PRs(w.Repo)
	if err != nil {
		return err
	}
	tip, err := prs.BranchHead(ctx, w.Base)
	if err != nil {
		return err //nolint:wrapcheck // GitHub errors name the branch
	}
	checks, err := prs.BaseChecks(ctx, tip)
	if err != nil {
		return err //nolint:wrapcheck // GitHub errors name the commit
	}
	b.logIgnored(w.Repo, w.Base, tip, checks)
	base := merge.Base{Ref: w.Base, Tip: tip, Checks: checks}
	open, repairing := openRepair(reps, w)
	switch {
	case base.Red() == "" && repairing && checks.Completed():
		return b.endRepair(ctx, open)
	case base.Red() == "":
		return nil
	case repairing && open.DecisionID == 0:
		return b.afterRerun(ctx, prs, base, open)
	case repairing:
		return b.applyRepair(ctx, open)
	}
	merges, err := b.afmMerges(ctx, w.Repo)
	if err != nil {
		return err
	}
	// Only a base red on afm's own merge is afm's to repair.
	i := slices.IndexFunc(merges, func(m afmMerge) bool { return m.commit == tip })
	if i < 0 {
		return nil
	}
	return b.startRepair(ctx, w, prs, base, merges[i])
}

// startRepair diagnoses a base merges[i] turned red and puts it to a
// person.
func (b *backend) startRepair(ctx context.Context, w watchedBase, prs pullRequests, base merge.Base, m afmMerge) error {
	rep := baseRepair{Repo: w.Repo, Base: w.Base, Tip: base.Tip, Merge: m.String(), Ticket: m.ticket, PR: m.pr, RunID: m.run,
		Failing: base.Checks.Failed()}
	var logs []github.FailedCheck
	if r, ok := prs.(failedLogReader); ok {
		got, err := r.FailedLogs(ctx, base.Tip)
		if err != nil {
			b.cfg.Log.Warn("read the red base's failed logs", "repo", w.Repo, "base", w.Base, "err", err)
		}
		logs = got
	}
	// A failure the merge did not touch is re-run once first.
	if done, err := b.rerunByItself(ctx, prs, rep, logs); done || err != nil {
		return err
	}
	flaky := b.flakiness(ctx, rep, readFailures(logs))
	if flaky.why != "" {
		rep.Flaky, rep.Jobs = flaky.why, rerunJobs(logs)
	}
	diag, problem := b.diagnose(ctx, rep, logs)
	d, err := decision.File(ctx, b.st, repairDecision(&rep, diag, problem, logs, flaky))
	if err != nil {
		return fmt.Errorf("put the red %s of %s to a person: %w", w.Base, w.Repo, err)
	}
	rep.DecisionID = d.ID
	b.cfg.Log.Info("asked a person how to repair a red base", "repo", w.Repo, "base", w.Base, "merge", rep.Merge, "decision", d.ID)
	return b.record(ctx, rep)
}

// endRepair ends a repair once its base is green: a decision still open is
// answered for the person, as nothing is left to decide.
func (b *backend) endRepair(ctx context.Context, rep baseRepair) error {
	if rep.DecisionID == 0 {
		// Only afm's own re-run was under way, and it passed.
		rep.Ended = true
		b.cfg.Log.Info("a red base's re-run passed; no decision was raised", "repo", rep.Repo, "base", rep.Base)
		err := b.rerunEvent(ctx, rep, fmt.Sprintf("afm's re-run of %s passed, so %s is green and no decision was raised.", rep.Base, rep.Base))
		return errors.Join(err, b.record(ctx, rep))
	}
	d, err := b.st.PersonDecisionByID(ctx, rep.DecisionID)
	if err != nil {
		return err //nolint:wrapcheck // the store says what it was doing
	}
	if leave := slices.Index(rep.Actions, repairLeave); d.State == store.PersonDecisionOpen && leave >= 0 {
		_, err := decision.Answer(ctx, b.st, d.ID, fmt.Sprint(leave+1), rep.Base+" is green again", "afm", decision.ViaAfm)
		if err != nil && !errors.Is(err, store.ErrClosed) {
			return err //nolint:wrapcheck // decision errors name the decision
		}
		if err == nil {
			err = b.st.MarkPersonDecisionApplied(ctx, d.ID)
		}
		if err != nil && !errors.Is(err, store.ErrClosed) {
			return err //nolint:wrapcheck // as above
		}
	}
	rep.Ended = true
	b.cfg.Log.Info("a red base is green again", "repo", rep.Repo, "base", rep.Base, "fix", rep.Fix)
	return b.record(ctx, rep)
}

// repairDecision is the decision put to a person for rep, setting the
// actions its options stand for: with a drafted fix, create and build it
// (recommended), revert the merge, or leave it to a person; with a product
// call or no diagnosis, no fix is offered. A failure that looks flaky
// offers a re-run of the failed job first (recommended), and a fix for the
// slow test afm drafts itself when the architect drafted none.
func repairDecision(rep *baseRepair, diag diagnosis, problem string, logs []github.FailedCheck, flaky flakiness) store.PersonDecision {
	var q strings.Builder
	q.WriteString(rep.red())
	q.WriteString(".")
	writeLogs(&q, logs)
	if problem != "" {
		fmt.Fprintf(&q, "\nafm could not diagnose it: %s.", problem)
	}
	if flaky.why != "" && diag.Verdict != verdictFix && diag.Verdict != verdictProduct {
		diag = slowTestDraft(*rep, flaky)
	}
	revert := fmt.Sprintf("Revert %s #%d on GitHub; afm merges into %s again once it is green", rep.Ticket, rep.PR, rep.Base)
	// Repairing a red base is the operator's call, unless it needs a
	// product one.
	d := store.PersonDecision{RunID: rep.RunID, Asker: decision.AskerAfm, Kind: store.PersonDecisionOperator,
		Tickets: []string{rep.Ticket}, Recommended: 1}
	switch diag.Verdict {
	case "":
		rep.Actions = []string{repairLeave, repairRevert}
		d.Options = []string{"Leave it to a person to diagnose", revert}
		d.Reason = "afm has no diagnosis to draft a fix from"
	case verdictProduct:
		rep.Requirement, d.Kind = diag.Requirement, store.PersonDecisionProduct
		fmt.Fprintf(&q, "\nThe failure needs a product call, so afm proposes no fix: it contradicts %s. %s", diag.Requirement, diag.Why)
		rep.Actions = []string{repairLeave, repairRevert}
		d.Options = []string{"Leave it to a person: " + diag.Requirement + " needs a product call", revert}
		d.Reason = diag.Why
	default:
		rep.Draft = &fixDraft{Summary: diag.Summary, Context: diag.Context, Criteria: diag.Criteria}
		fmt.Fprintf(&q, "\nafm drafted a fix ticket:\n  %s\n  Context: %s\n  Acceptance criteria:", diag.Summary, diag.Context)
		for _, c := range diag.Criteria {
			fmt.Fprintf(&q, "\n  * %s", c)
		}
		rep.Actions = []string{repairCreate, repairRevert, repairLeave}
		d.Options = []string{fmt.Sprintf("Create the fix ticket and build it ahead of every other ticket in %s", rep.Repo), revert,
			"Leave it to a person"}
		d.Reason = diag.Why
	}
	if flaky.why != "" {
		fmt.Fprintf(&q, "\nIt looks flaky: %s, so a re-run of the failed job may pass.", flaky.why)
		rep.Actions = append([]string{repairRerun}, rep.Actions...)
		d.Options = append([]string{"Re-run the failed job once (looks flaky)"}, d.Options...)
		d.Reason = flaky.why
	}
	d.Question = q.String()
	if strings.TrimSpace(d.Reason) == "" {
		d.Reason = "the architect gave no reason"
	}
	return d
}

// questionLogLines is how much of each failed log the decision quotes: the
// lines around what failed, or the end when none is marked.
const questionLogLines = 12

func writeLogs(b *strings.Builder, logs []github.FailedCheck) {
	for _, f := range logs {
		if f.Log == "" {
			continue
		}
		lines := github.FailureLines(f.Log)
		if len(lines) == 0 {
			all := strings.Split(strings.TrimRight(f.Log, "\n"), "\n")
			lines = all[max(0, len(all)-questionLogLines):]
		}
		fmt.Fprintf(b, "\n%s:\n  %s", f.Name, strings.Join(lines[:min(len(lines), questionLogLines)], "\n  "))
	}
}
