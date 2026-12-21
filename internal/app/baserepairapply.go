package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// repairOf is the repair decision id put to a person, if it is one.
func (b *backend) repairOf(ctx context.Context, id int64) (baseRepair, bool, error) {
	reps, err := readRepairs(ctx, b.st)
	if err != nil {
		return baseRepair{}, false, err
	}
	for _, r := range reps {
		if r.DecisionID == id {
			return r, true, nil
		}
	}
	return baseRepair{}, false, nil
}

// applyRepair carries out a person's answer to rep's decision, once: a yes
// creates the fix ticket and starts it building, a revert or leaving it
// says what the person does next. A decision still open, or applied
// already, is left as it is.
func (b *backend) applyRepair(ctx context.Context, rep baseRepair) error {
	d, err := b.st.PersonDecisionByID(ctx, rep.DecisionID)
	if err != nil {
		return err //nolint:wrapcheck // the store says what it was doing
	}
	if d.State != store.PersonDecisionAnswered || !d.AppliedAt.IsZero() || d.Answer < 1 || d.Answer > len(rep.Actions) {
		return nil
	}
	// Marked first, so an answer read by the sweep and given in afm at
	// once creates one ticket.
	if err := b.st.MarkPersonDecisionApplied(ctx, d.ID); errors.Is(err, store.ErrClosed) {
		return nil
	} else if err != nil {
		return err //nolint:wrapcheck // as above
	}
	by := d.AnsweredBy
	var detail string
	switch rep.Actions[d.Answer-1] {
	case repairCreate:
		detail = b.createFix(ctx, &rep)
	case repairRerun:
		detail = b.rerunFailed(ctx, &rep, by)
	case repairRevert:
		rep.Outcome = fmt.Sprintf("%s chose to revert #%d", by, rep.PR)
		detail = fmt.Sprintf("afm never merges on its own: revert #%d (%s) on GitHub; afm merges into %s again once it is green",
			rep.PR, rep.Merge, rep.Base)
	default:
		rep.Outcome = "left to " + by
		detail = fmt.Sprintf("%s of %s is left to %s; afm merges into it again once it is green", rep.Base, rep.Repo, by)
	}
	b.cfg.Log.Info("applied the answer to a red base", "repo", rep.Repo, "decision", d.ID, "detail", detail)
	return errors.Join(b.repairStep(ctx, rep, by, detail), b.record(ctx, rep))
}

// repairStep records what applying the answer did, as the decision's page
// shows it.
func (b *backend) repairStep(ctx context.Context, rep baseRepair, by, detail string) error {
	body, err := json.Marshal(struct {
		Decision int64  `json:"decision_id"`
		Ticket   string `json:"ticket"`
		By       string `json:"by"`
		Step     string `json:"step"`
		Detail   string `json:"detail"`
	}{rep.DecisionID, rep.Ticket, by, "repair", detail})
	if err != nil {
		return fmt.Errorf("record applying decision %d: %w", rep.DecisionID, err)
	}
	return b.event(ctx, rep.RunID, scheduler.EventDecisionApplied, rep.Ticket, string(body))
}

// createFix creates rep's drafted fix ticket in the epic's tracker and
// starts a run building it alone, on the merged run's options, approved by
// the person's yes. It returns what it did, in words; what failed is said
// there too, since the answer is applied either way.
func (b *backend) createFix(ctx context.Context, rep *baseRepair) string {
	r, err := b.st.GetRun(ctx, rep.RunID)
	if err != nil {
		return fmt.Sprintf("afm could not read run %d to create the fix ticket: %v", rep.RunID, err)
	}
	o, found, err := b.fixOptions(ctx, r, rep.Ticket)
	if err != nil {
		return fmt.Sprintf("afm could not read run %d's options to create the fix ticket: %v", r.ID, err)
	}
	p, err := b.packOf(ctx, o.Pack)
	if err != nil {
		return fmt.Sprintf("afm could not load the pack to create the fix ticket: %v", err)
	}
	tr, err := b.creator(p)
	if err != nil {
		return fmt.Sprintf("afm could not open the tracker to create the fix ticket: %v", err)
	}
	tk, err := tr.Create(ctx, tracker.NewTicket{Team: p.Tracker.Team, Project: r.Epic, Status: p.Statuses.Ready, Title: rep.Draft.Summary,
		Description: fixBody(*rep), Priority: 1})
	if err != nil {
		return fmt.Sprintf("afm could not create the fix ticket: %v", err)
	}
	rep.Fix, rep.FixURL = tk.Key, tk.URL
	if !found {
		return fmt.Sprintf("created %s; afm kept no options for run %d, so start it with afm run --tickets %s", tk.Key, r.ID, tk.Key)
	}
	o.Tickets, o.AutoApprovePlan, o.Continue = []string{tk.Key}, true, 0
	run, err := b.StartRun(ctx, o)
	if err != nil {
		return fmt.Sprintf("created %s, but its run could not start: %v; start it with afm run --tickets %s", tk.Key, err, tk.Key)
	}
	rep.FixRun = run.ID
	return fmt.Sprintf("created %s and started run %d building it ahead of every other ticket in %s", tk.Key, run.ID, rep.Repo)
}

// fixOptions are the options a fix of key, merged in run r, is built with:
// those r started with, else those of its plan or epic build. found is
// false with none.
func (b *backend) fixOptions(ctx context.Context, r store.Run, key string) (cli.RunOptions, bool, error) {
	rs, err := b.st.RunStart(ctx, r.ID)
	if err == nil {
		var o cli.RunOptions
		if err := json.Unmarshal([]byte(rs.Options), &o); err != nil {
			return cli.RunOptions{}, false, fmt.Errorf("read run %d's options: %w", r.ID, err)
		}
		return o, true, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return cli.RunOptions{}, false, err //nolint:wrapcheck // the store says what it was doing
	}
	return b.runOptionsOf(ctx, r, key)
}

// fixBody is the fix ticket's description: its repo, context with the
// failing checks and the merge, and its criteria under the heading
// planning finds them by.
func fixBody(rep baseRepair) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Repo: %s\n\n## Context\n\n%s\n\n%s.\n\n## Acceptance criteria\n\n", rep.Repo, rep.Draft.Context, rep.red())
	for _, c := range rep.Draft.Criteria {
		fmt.Fprintf(&b, "* %s\n", c)
	}
	return b.String()
}
