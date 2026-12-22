package app

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/merge"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// draftGreenLimit is how long a draft may stay green before afm's watchdog
// takes it as stuck: the sweep runs every five minutes, so a draft it can
// mark ready is marked well within it.
const draftGreenLimit = 15 * time.Minute

// EventDraftStuck is the watchdog finding a draft green for over
// draftGreenLimit that afm has not marked ready; its body says why, once
// per head.
const EventDraftStuck = "pr_draft_stuck"

// greenness is whether a pull request's CI passed on its head: byRun when
// the run's last CI verdict on it was ci_passed, else on GitHub's read.
// since is since when, as near as afm knows, and wasStuck says afm already
// took it as stuck on that head, saying stuckWhy.
type greenness struct {
	byRun    bool
	github   bool
	since    time.Time
	wasStuck bool
	stuckWhy string
}

func (g greenness) green() bool { return g.byRun || g.github }

// greenOf reads whether o's pull request, read as f, is green on its head.
// The run's verdict says when; with none, afm's recorded wait on the same
// head says since when it has waited, which is no later than CI passed.
func (b *backend) greenOf(ctx context.Context, o openPR, f merge.Facts) greenness {
	head := f.Pull.HeadSHA
	g := greenness{github: f.Checks.Passed()}
	evs, err := b.st.ListSubjectEvents(ctx, o.run.ID, o.ticket.Key, scheduler.CIEventKinds...)
	if err != nil {
		b.cfg.Log.Warn("read the run's CI verdicts", "run", o.run.ID, "ticket", o.ticket.Key, "err", err)
	}
	var at time.Time
	at, g.byRun = scheduler.PassedOn(evs, head)
	// The verdict is as old as its read: a counted check GitHub shows
	// failed now overrides it.
	if _, ignored := b.countedChecks(evs, head, f.Checks); slices.ContainsFunc(f.Checks.Failing,
		func(name string) bool { return !github.CheckListed(name, ignored) }) {
		g.byRun = false
	}
	if !g.green() || f.Pull.State != github.Open || !f.Pull.Draft {
		return g
	}
	recs, err := b.st.PRWaits(ctx, o.run.ID)
	if err != nil {
		b.cfg.Log.Warn("read the recorded pull request waits", "run", o.run.ID, "err", err)
	}
	prev := recs[o.ticket.Key]
	same := prev.PR == o.ticket.PR && prev.Head == head && !prev.Since.IsZero()
	g.wasStuck = same && prev.Kind == store.PRWaitStuck
	if g.wasStuck {
		g.stuckWhy = prev.Waits
	}
	switch {
	case g.byRun:
		g.since = at
	case g.wasStuck:
		// Its Since is when it became stuck, already past the limit.
		g.since = prev.Since.Add(-draftGreenLimit)
	case same:
		g.since = prev.Since
	default:
		g.since = b.now()
	}
	return g
}

// countedChecks are the checks that count on head, sorted, of those GitHub
// shows in now and those the run's verdict in evs counted; ignored are
// those left out, the pack's [ci] ignore and what the verdict says the run
// ignores.
func (b *backend) countedChecks(evs []store.Event, head string, now github.Checks) (counted, ignored []string) {
	counted, ignored = scheduler.VerdictChecks(evs, head)
	ignored = append(ignored, b.cfg.Pack.CI.Ignore...)
	counted = slices.DeleteFunc(append(counted, now.Names...),
		func(name string) bool { return github.CheckListed(name, ignored) })
	slices.Sort(counted)
	return slices.Compact(counted), ignored
}

// draftWait says why ticket t's pull request in run runID is still a draft
// though the run's CI verdict ci on it is passed, as the sweep last
// recorded it: what holds it back, that afm is about to mark it ready, or
// that it is stuck. Empty unless it is a green draft; a store
// that cannot be read is logged and says nothing, as the rest of the
// ticket still shows.
func (b *backend) draftWait(ctx context.Context, runID int64, t store.Ticket, ci string) string {
	if t.State != scheduler.StateReview || t.PR == 0 || ci != scheduler.CIPassed {
		return ""
	}
	recs, err := b.st.PRWaits(ctx, runID)
	if err != nil {
		b.cfg.Log.Warn("read the recorded pull request waits", "run", runID, "err", err)
		return ""
	}
	rec := recs[t.Key]
	if rec.PR != t.PR || !rec.Read.Draft {
		return ""
	}
	return rec.Waits
}

// settledWhenGreen says nothing but CI holds f's pull request back from
// being marked ready: no must-fix, not behind its base.
func settledWhenGreen(f merge.Facts) bool {
	f.Checks = github.Checks{Total: max(f.Checks.Total, 1)}
	return len(merge.Assess(f).Unsettled) == 0
}

// stuck says the draft has been green for draftGreenLimit or more.
func (w prWait) stuck(now time.Time) bool {
	return !w.green.IsZero() && !now.Before(w.green.Add(draftGreenLimit))
}

// noteStuck records that a draft green for over draftGreenLimit is not
// marked ready, and why, as a wait on a person: the inbox and needs-me show
// it. The first time on a head it is logged and written to the timeline.
func (b *backend) noteStuck(ctx context.Context, w prWait, head, why string) (prWait, bool, error) {
	text := fmt.Sprintf("is green and still a draft after %s: afm has not marked it ready for review, as %s; "+
		"fix that, or mark it ready on GitHub", draftGreenLimit, why)
	w, ok, err := b.note(ctx, w, head, store.PRWaitStuck, text)
	if err != nil || w.wasStuck {
		return w, ok, err
	}
	b.cfg.Log.Warn("a green draft afm has not marked ready", "run", w.o.run.ID, "ticket", w.o.ticket.Key,
		"pr", w.pull.Number, "head", head, "green_since", w.green, "reason", why)
	return w, ok, b.event(ctx, w.o.run.ID, EventDraftStuck, w.o.ticket.Key, fmt.Sprintf("#%d %s", w.pull.Number, text))
}

// readyRefused is a draft afm could not mark ready: once it has been green
// for draftGreenLimit it waits on a person, saying GitHub refused. err is
// returned either way, so the sweep logs it.
func (b *backend) readyRefused(ctx context.Context, w prWait, ok bool, err error) (prWait, bool, error) {
	if !w.stuck(b.now()) {
		return w, ok, err
	}
	stuck, _, serr := b.noteStuck(ctx, w, w.pull.HeadSHA, "GitHub refused to mark it ready: "+err.Error())
	if serr != nil {
		return w, ok, fmt.Errorf("%w; and recording it stuck: %w", err, serr)
	}
	return stuck, true, err
}
