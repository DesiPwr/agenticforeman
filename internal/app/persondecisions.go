package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// OpenDecisions are every run's decisions waiting for a person, oldest
// first.
func (b *backend) OpenDecisions(ctx context.Context) ([]api.PersonDecision, error) {
	ds, err := b.st.OpenPersonDecisions(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	return withCanAsk(toPersonDecisions(ds), b.canAsk()), nil
}

// AnswerDecision records a person's answer given through afm. The first
// answer stands, whether given here or in the tracker.
func (b *backend) AnswerDecision(ctx context.Context, id int64, o api.AnswerOptions) (api.PersonDecision, error) {
	if err := b.answerLoop(ctx, id, o); err != nil {
		return api.PersonDecision{}, err
	}
	d, err := decision.Answer(ctx, b.st, id, o.Option, o.Note, o.By, decision.ViaAfm)
	switch {
	case errors.Is(err, store.ErrClosed):
		return api.PersonDecision{}, fmt.Errorf("%w: %w", api.ErrConflict, err)
	case errors.Is(err, decision.ErrNoSuchOption):
		return api.PersonDecision{}, fmt.Errorf("%w: %w", api.ErrInvalid, err)
	case err != nil:
		return api.PersonDecision{}, apiErr(err)
	}
	pd := toPersonDecision(d)
	// A red base's decision is applied by afm itself, at once.
	if rep, ok, err := b.repairOf(ctx, d.ID); err != nil || ok {
		if err == nil {
			err = b.applyRepair(ctx, rep)
		}
		pd.Applies = "afm applies it now."
		return pd, err
	}
	if d.IntakeID != 0 {
		if pd.Applies, err = b.intakeApplies(ctx, d.IntakeID); err != nil {
			return pd, err
		}
		if b.resumeDrafting(ctx, d.IntakeID) {
			pd.Applies = fmt.Sprintf("Every question of intake %d is answered; afm is drafting it now.", d.IntakeID)
		}
		return pd, nil
	}
	// A repo question is applied to its waiting plan at once; one that
	// fails is tried again by the next sweep.
	if err := b.applyRepoAnswer(ctx, d); err != nil {
		b.cfg.Log.Warn("apply a repo answer to its plan", "decision", d.ID, "err", err)
	}
	if pd.Applies, err = b.afterAnswer(ctx, d); err != nil {
		return pd, err
	}
	// Read again: continuing the run may have applied it already.
	if now, err := b.st.PersonDecisionByID(ctx, d.ID); err == nil {
		d = now
	}
	pd.NotApplied, err = b.notApplied(ctx, d)
	return pd, err
}

// applyingRun is the running run that applies the answer to decision id,
// found as that run itself finds it: the run that raised it, else one in
// its tickets' repo that holds one of its tickets (scheduler.AppliesDecision).
// ok is false with none.
func (b *backend) applyingRun(ctx context.Context, id int64) (int64, bool, error) {
	running, err := b.st.ListRuns(ctx, store.RunRunning)
	if err != nil {
		return 0, false, err //nolint:wrapcheck // store errors say what failed
	}
	for _, r := range running {
		ds, err := b.st.RepoUnappliedPersonDecisions(ctx, r.ID)
		if err != nil {
			return 0, false, err //nolint:wrapcheck // as above
		}
		i := slices.IndexFunc(ds, func(d store.PersonDecision) bool { return d.ID == id })
		if i < 0 {
			continue
		}
		ok, err := b.runApplies(ctx, r.ID, ds[i])
		if err != nil || ok {
			return r.ID, ok, err
		}
	}
	return 0, false, nil
}

// runApplies reports whether running run runID applies the answer to d.
func (b *backend) runApplies(ctx context.Context, runID int64, d store.PersonDecision) (bool, error) {
	if d.RunID == runID {
		return true, nil
	}
	raiser, err := b.st.GetRun(ctx, d.RunID)
	if err != nil {
		return false, err //nolint:wrapcheck // store errors say what failed
	}
	var holdErr error
	ok := scheduler.AppliesDecision(d, runID, raiser.State == store.RunRunning, func(key string) bool {
		held, err := runHolds(ctx, b.st, runID, key)
		if err != nil && holdErr == nil {
			holdErr = fmt.Errorf("read whether run %d holds %s: %w", runID, key, err)
		}
		return held
	})
	return ok, holdErr
}

// runHolds reports whether key is run runID's own ticket, as its scheduler
// judges it: in its plan, or, for a run without one, among its tickets.
func runHolds(ctx context.Context, st *store.Store, runID int64, key string) (bool, error) {
	saved, err := st.GetPlan(ctx, runID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		_, err := st.GetTicket(ctx, runID, key)
		if errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		return err == nil, err //nolint:wrapcheck // store errors say what failed
	case err != nil:
		return false, err //nolint:wrapcheck // as above
	}
	p, err := plan.Load(saved.Body)
	if err != nil {
		return false, err //nolint:wrapcheck // plan errors say what failed
	}
	return p.Planned(key), nil
}

// Decision is one decision, open or answered, with what afm did with its
// answer so far.
func (b *backend) Decision(ctx context.Context, id int64) (api.PersonDecision, error) {
	d, err := b.st.PersonDecisionByID(ctx, id)
	if err != nil {
		return api.PersonDecision{}, apiErr(err)
	}
	return b.withApplied(ctx, d)
}

// TicketDecisions are every run's decisions that affect key, newest first,
// each with what afm did with its answer so far.
func (b *backend) TicketDecisions(ctx context.Context, key string) ([]api.PersonDecision, error) {
	ds, err := b.st.TicketPersonDecisions(ctx, key)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	out := make([]api.PersonDecision, 0, len(ds))
	for _, d := range ds {
		pd, err := b.withApplied(ctx, d)
		if err != nil {
			return nil, err
		}
		out = append(out, pd)
	}
	return out, nil
}

// withApplied is d with each step afm recorded applying its answer, in
// whichever run applied it. An open decision has none.
func (b *backend) withApplied(ctx context.Context, d store.PersonDecision) (api.PersonDecision, error) {
	pd := toPersonDecision(d)
	if d.State == store.PersonDecisionOpen {
		pd.CanAsk = askable(pd, b.canAsk())
		return pd, nil
	}
	evs, err := b.st.DecisionEvents(ctx, scheduler.EventDecisionApplied, d.ID)
	if err != nil {
		return api.PersonDecision{}, err //nolint:wrapcheck // store errors say what failed
	}
	for _, e := range evs {
		var s struct{ Ticket, Step, Detail string }
		// A body that does not read still says which ticket it was on.
		_ = json.Unmarshal([]byte(e.Body), &s)
		pd.Applied = append(pd.Applied, api.AppliedStep{At: e.CreatedAt, RunID: e.RunID, Ticket: cmp.Or(s.Ticket, e.Subject), Step: s.Step, Detail: s.Detail})
	}
	pd.NotApplied, err = b.notApplied(ctx, d)
	return pd, err
}

// notAppliedItems are the inbox notices that an answered decision's run
// ended before it applied the answer, oldest first, each with the command
// that applies it.
func (b *backend) notAppliedItems(ctx context.Context) ([]api.InboxItem, error) {
	ds, err := b.st.UnappliedPersonDecisions(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	var items []api.InboxItem
	for _, d := range ds {
		why, err := b.notApplied(ctx, d)
		if err != nil {
			return nil, err
		}
		if why == "" {
			continue
		}
		items = append(items, api.InboxItem{Kind: api.InboxAnswerNotApplied, Subject: d.Asker, RunID: d.RunID, Decision: d.ID,
			Text: fmt.Sprintf("decision %d for %s, answered by %s: %s", d.ID, strings.Join(d.Tickets, ", "), d.AnsweredBy, why)})
	}
	return items, nil
}

// errNoComments is why the sweep reads no answers from a tracker that
// cannot read comments.
var errNoComments = errors.New("the tracker cannot read comments, so answers are read only in afm")

// commentLister is the opened tracker as one that reads comments.
func commentLister(t orgTracker, err error) (tracker.CommentLister, error) {
	if err != nil {
		return nil, err
	}
	c, ok := t.(tracker.CommentLister)
	if !ok {
		return nil, errNoComments
	}
	return c, nil
}

// readAnswers records answers given on question tickets, for decisions of
// any run, so one answered after its run ended frees its tickets for the
// next run. Runs read their own repo's answers as they go.
func (b *backend) readAnswers(ctx context.Context) error {
	open, err := b.st.OpenPersonDecisions(ctx)
	if err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	if !slices.ContainsFunc(open, func(d store.PersonDecision) bool { return d.TrackerKey != "" }) {
		return nil
	}
	tr, err := b.cfg.Answers()
	if err != nil {
		return err
	}
	return decision.ReadAnswers(ctx, b.st, tr, open) //nolint:wrapcheck // decision errors name the decision
}

func toPersonDecision(d store.PersonDecision) api.PersonDecision {
	pd := api.PersonDecision{
		ID: d.ID, RunID: d.RunID, Asker: d.Asker, Kind: d.Kind, Question: d.Question, Tickets: d.Tickets, Hold: d.Hold,
		Options: d.Options, Recommended: d.Recommended, Reason: d.Reason, State: d.State, Answer: d.Answer,
		Note: d.Note, AnsweredBy: d.AnsweredBy, AnsweredAt: d.AnsweredAt, TrackerKey: d.TrackerKey,
		TrackerURL: d.TrackerURL, Filed: d.CreatedAt, AppliedAt: d.AppliedAt, AppliedBy: d.AppliedBy, AppliedNote: d.AppliedNote,
		IntakeID: d.IntakeID, Clauses: d.Clauses, Owner: d.Owner,
		TrackerAnswer: d.TrackerAnswer, TrackerAnswerBy: d.TrackerAnswerBy,
		TrackerAttempts: d.TrackerAttempts, TrackerError: d.TrackerError, ApplyError: d.ApplyError,
		Title: d.Title, OnlyProductOwner: d.OnlyProductOwner, InTrackerBecause: d.TrackerBecause,
	}
	if d.Requirement.Complete() {
		pd.Requirement = d.Requirement.String()
	}
	if _, err := d.OneLine(); err != nil && d.TrackerKey == "" {
		pd.NeedsTitle = true
	}
	return pd
}

// decisionItems are every run's open decisions as inbox items, oldest
// first: the question, its numbered options with the recommended one
// marked, and how to answer.
func decisionItems(open []store.PersonDecision, canAsk bool) []api.InboxItem {
	items := make([]api.InboxItem, 0, len(open))
	for _, d := range open {
		ask := askable(toPersonDecision(d), canAsk)
		items = append(items, api.InboxItem{Kind: "decision", Subject: d.Asker, RunID: d.RunID, Decision: d.ID,
			Options: d.Options, Text: decisionText(d, ask), CanAsk: ask})
	}
	return items
}

func decisionText(d store.PersonDecision, canAsk bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "decision %d for %s: %s", d.ID, strings.Join(d.Tickets, ", "), d.Question)
	if d.IntakeID != 0 {
		about := "the whole document"
		if len(d.Clauses) > 0 {
			about = strings.Join(d.Clauses, ", ")
		}
		fmt.Fprintf(&b, "\n  intake %d asks %s, about %s; drafting waits for it", d.IntakeID, cmp.Or(d.Owner, "a person"), about)
	}
	for i, o := range d.Options {
		fmt.Fprintf(&b, "\n  %d. %s", i+1, o)
		if i+1 == d.Recommended {
			fmt.Fprintf(&b, " (recommended: %s)", d.Reason)
		}
	}
	if d.ApplyError != "" {
		fmt.Fprintf(&b, "\n  open again: %s", d.ApplyError)
	}
	b.WriteString(trackerFilingText(d))
	if d.TrackerAnswer != "" {
		fmt.Fprintf(&b, "\n  %s answered in %s: %q, which names none of the options; pick the one it means",
			d.TrackerAnswerBy, d.TrackerKey, d.TrackerAnswer)
	}
	fmt.Fprintf(&b, "\n  answer with afm decide %d <option> [note]", d.ID)
	if canAsk {
		fmt.Fprintf(&b, ", or ask it in the tracker with afm decide ask %d", d.ID)
	}
	return b.String()
}

// trackerFilingText says how filing the decision's question went: the
// ticket it is asked in, or the failed tries to file one.
func trackerFilingText(d store.PersonDecision) string {
	var b strings.Builder
	if d.TrackerKey != "" {
		fmt.Fprintf(&b, "\n  also asked in %s", trackerRef(d.TrackerKey, d.TrackerURL))
		if d.TrackerError != "" {
			fmt.Fprintf(&b, "; it is kept, though: %s", d.TrackerError)
		}
	}
	if d.TrackerKey == "" && d.TrackerAttempts > 0 {
		fmt.Fprintf(&b, "\n  filing its question in the tracker failed %d times: %s", d.TrackerAttempts, d.TrackerError)
		if d.TrackerAttempts >= decision.MaxFilingAttempts {
			b.WriteString("; afm tries no more")
		}
	}
	return b.String()
}

// trackerRef is a tracker ticket's key with its link, when afm has it.
func trackerRef(key, url string) string {
	if url == "" {
		return key
	}
	return fmt.Sprintf("%s (%s)", key, url)
}
