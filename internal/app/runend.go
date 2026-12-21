package app

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// errUnfinished is why a run whose scheduler ran out of work stopped rather
// than finished: tickets it planned are not done. Such a run can be
// continued once what held them is fixed.
var errUnfinished = errors.New("planned tickets not done")

// neverStarted is the state a planned ticket the run never recorded is
// counted under.
const neverStarted = "not started"

// leftOver is what run runID left undone: every ticket its plan builds and
// every ticket it recorded, less those merged (done), deliberately dropped
// (closed: the pull request was closed unmerged; dropped: closed in the
// tracker, or taken out with afm drop, before it was built) or moved to a
// new run by a person's resume.
type leftOver struct {
	planned int
	open    []store.Ticket // ordered by key
}

func leftOvers(ctx context.Context, st *store.Store, runID int64) (leftOver, error) {
	all := map[string]store.Ticket{}
	saved, err := st.GetPlan(ctx, runID)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return leftOver{}, err //nolint:wrapcheck // store errors say what failed
	default:
		p, err := plan.Load(saved.Body)
		if err != nil {
			return leftOver{}, err //nolint:wrapcheck // plan errors say what failed
		}
		for _, e := range p.Tickets {
			all[e.Key] = store.Ticket{Key: e.Key, State: neverStarted}
		}
	}
	tickets, err := st.ListTickets(ctx, runID)
	if err != nil {
		return leftOver{}, err //nolint:wrapcheck // as above
	}
	for _, t := range tickets {
		all[t.Key] = t
	}
	out := leftOver{planned: len(all)}
	for _, t := range all {
		// A ticket moved to another run is that run's to finish.
		if !slices.Contains([]string{scheduler.StateDone, scheduler.StateClosed, scheduler.StateDropped, scheduler.StateMoved}, t.State) {
			out.open = append(out.open, t)
		}
	}
	slices.SortFunc(out.open, func(a, b store.Ticket) int { return strings.Compare(a.Key, b.Key) })
	return out, nil
}

// String says how many tickets are not done and in which states, as
// "2 of 25 planned tickets not done: every remaining ticket is held (DEV-1, DEV-2)".
func (l leftOver) String() string {
	var states []string
	keys := map[string][]string{}
	for _, t := range l.open {
		if _, ok := keys[t.State]; !ok {
			states = append(states, t.State)
		}
		keys[t.State] = append(keys[t.State], t.Key)
	}
	slices.Sort(states)
	head := fmt.Sprintf("%d of %d planned tickets not done", len(l.open), l.planned)
	if len(states) == 1 {
		return fmt.Sprintf("%s: every remaining ticket is %s (%s)", head, states[0], strings.Join(keys[states[0]], ", "))
	}
	parts := make([]string, len(states))
	for i, s := range states {
		parts[i] = fmt.Sprintf("%d %s (%s)", len(keys[s]), s, strings.Join(keys[s], ", "))
	}
	return head + ": " + strings.Join(parts, ", ")
}

// unfinished is errUnfinished saying what run runID left undone, or nil
// when it left nothing. A failed read stops the run too: it can be
// continued, while a run wrongly finished could not.
func unfinished(ctx context.Context, st *store.Store, runID int64) error {
	l, err := leftOvers(ctx, st, runID)
	if err != nil {
		return fmt.Errorf("read what the run left undone: %w", err)
	}
	if len(l.open) == 0 {
		return nil
	}
	return unfinishedError{l}
}

// unfinishedError is errUnfinished with what was left, so the run's end
// reads as what it left rather than as the sentinel's words.
type unfinishedError struct{ l leftOver }

func (e unfinishedError) Error() string { return e.l.String() }
func (e unfinishedError) Unwrap() error { return errUnfinished }

// continuable says whether run r can be continued: a stopped run, and a
// finished one with planned tickets not done, as an older afm recorded a
// run that ran out of work. It returns what such a finished run left.
func continuable(ctx context.Context, st *store.Store, r store.Run) (bool, leftOver, error) {
	switch r.State {
	case store.RunStopped:
		return true, leftOver{}, nil
	case store.RunFinished:
		l, err := leftOvers(ctx, st, r.ID)
		return err == nil && len(l.open) > 0, l, err
	}
	return false, leftOver{}, nil
}

// withEnd adds to out why run r ended and whether it can be continued: its
// end event says why, else, for a finished run left with tickets not done,
// what it left.
func (b *backend) withEnd(ctx context.Context, r store.Run, out *api.Run) error {
	ok, l, err := continuable(ctx, b.st, r)
	if err != nil {
		return err
	}
	out.Continuable = ok
	stuck, err := cannotContinue(ctx, b.st, r)
	if err != nil {
		return err
	}
	if stuck {
		out.Continuable, out.CannotContinue = false, notContinuedWhy
	}
	if r.State == store.RunFinished && ok {
		out.Ended = "marked finished by an older afm, but " + l.String()
		return nil
	}
	if r.State != store.RunFinished && r.State != store.RunStopped {
		return nil
	}
	evs, err := b.st.ListSubjectEvents(ctx, r.ID, "run", api.EventRunEnded)
	if err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	if len(evs) > 0 {
		out.Ended = evs[len(evs)-1].Body
	}
	return b.endWithMoves(ctx, r, out)
}

// leftOverText is what an end that ran out of work says it left, from
// the count to the end of it, as leftOver.String writes it.
var leftOverText = regexp.MustCompile(`\d+ of \d+ planned tickets not done.*$`)

// endWithMoves makes out's end name each ticket of r a person's resume
// moved to another run since r ended, and say what r left without them:
// they are the new run's to finish, not tickets r left undone.
func (b *backend) endWithMoves(ctx context.Context, r store.Run, out *api.Run) error {
	tickets, err := b.st.ListTickets(ctx, r.ID)
	if err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	moved := movedText(tickets)
	if moved == "" {
		return nil
	}
	if leftOverText.MatchString(out.Ended) {
		l, err := leftOvers(ctx, b.st, r.ID)
		if err != nil {
			return err
		}
		left := "no planned ticket is left undone here"
		if len(l.open) > 0 {
			left = l.String()
		}
		out.Ended = leftOverText.ReplaceAllLiteralString(out.Ended, left)
	}
	out.Ended = strings.TrimPrefix(out.Ended+"; "+moved, "; ")
	return nil
}

// endText is the status text's lines on why run r ended and how to continue it.
func endText(r api.Run) string {
	if r.Ended == "" && !r.Continuable && r.CannotContinue == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n")
	if r.Ended != "" {
		fmt.Fprintf(&b, "Ended: %s\n", r.Ended)
	}
	if r.Continuable {
		fmt.Fprintf(&b, "Continue it with: afm run --continue %d\n", r.ID)
	}
	if r.CannotContinue != "" {
		fmt.Fprintf(&b, "It cannot be continued: %s. %s\n", r.CannotContinue, buildAgainText(r))
	}
	for _, d := range r.Decisions {
		b.WriteString(pendingText(d) + "\n")
	}
	return b.String()
}

// buildAgainText says how a stopped run's tickets are built when the run
// cannot be continued: a new run, which takes up its open pull requests.
func buildAgainText(r api.Run) string {
	if r.Epic == "" {
		return "Start a new run of its tickets, which takes up its open pull requests."
	}
	return fmt.Sprintf("Its tickets not done are offered to build again: build epic %s again from its page, "+
		"or start a new run of them; the new run takes up its open pull requests.", r.Epic)
}

// pendingText is one line on a decision still to come to an end for an
// ended run's tickets: open, not applied, or waiting to be applied.
func pendingText(d api.PersonDecision) string {
	about := fmt.Sprintf("decision %d for %s", d.ID, strings.Join(d.Tickets, ", "))
	switch {
	case d.State == store.PersonDecisionOpen:
		return fmt.Sprintf("Open: %s: %s (afm decide %d <option>)", about, strings.TrimSpace(d.Question), d.ID)
	case d.NotApplied != "":
		return fmt.Sprintf("Answered, not applied: %s: %s", about, d.NotApplied)
	}
	return fmt.Sprintf("Answered, to be applied: %s, by %s", about, d.AnsweredBy)
}

// runDecisions are the decisions still to come to an end for run runID's
// tickets, each with what afm did with its answer so far.
func (b *backend) runDecisions(ctx context.Context, runID int64) ([]api.PersonDecision, error) {
	ds, err := b.st.RunPendingPersonDecisions(ctx, runID)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	var out []api.PersonDecision
	for _, d := range ds {
		pd, err := b.withApplied(ctx, d)
		if err != nil {
			return nil, err
		}
		out = append(out, pd)
	}
	return out, nil
}
