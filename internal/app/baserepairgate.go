package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// repairGate keeps a run's tickets from starting while a fix ticket of a
// red base in their repo has yet to make it green: the fix builds first.
// It reads only the store, so a run outside the server is held too.
type repairGate struct {
	st    *store.Store
	runID int64
}

// FixFirst is why key waits for a fix ticket, empty when it waits for
// none. A fix never waits for itself or another repo's fix, and a fix a
// person took over, or whose wait an operator released, holds nothing.
func (g repairGate) FixFirst(ctx context.Context, key string) (string, error) {
	r, err := g.st.GetRun(ctx, g.runID)
	if err != nil {
		return "", err //nolint:wrapcheck // the store says what it was doing
	}
	repo := r.Repo
	if t, err := g.st.GetTicket(ctx, g.runID, key); err == nil && t.Repo != "" {
		repo = t.Repo
	}
	reps, err := readRepairs(ctx, g.st)
	if err != nil {
		return "", err
	}
	for _, rep := range reps {
		if rep.Ended || rep.Fix == "" || rep.Fix == key || !strings.EqualFold(rep.Repo, repo) || handedOver(ctx, g.st, rep) != "" {
			continue
		}
		return fmt.Sprintf("waits for the fix %s: %s of %s is red since %s, and its fix builds first", rep.Fix, rep.Base, rep.Repo, rep.Merge), nil
	}
	return "", nil
}

// handedOver is why rep's fix no longer holds the other tickets of its
// repo, empty while it does: an operator released the wait, or a person
// took the fix over, its ticket dropped, closed, parked by a decision (as
// "fix it by hand" does) or held by hand. The base stays red either way,
// and the repair stays open until it is green.
func handedOver(ctx context.Context, st *store.Store, rep baseRepair) string {
	if r := rep.Released; r != nil {
		return fmt.Sprintf("released by %s (%s): a person is fixing it by hand", r.By, r.Reason)
	}
	t, ok := fixTicket(ctx, st, rep)
	if ok && (t.State == scheduler.StateDropped || t.State == scheduler.StateClosed || scheduler.OutByPerson(t)) {
		return "taken over: a person is fixing it by hand"
	}
	return ""
}

// fixTicket is rep's fix ticket where it now is, followed into the run a
// resume moved it to, at most maxMoves times. One that cannot be read is
// not found, and keeps holding its repo.
func fixTicket(ctx context.Context, st *store.Store, rep baseRepair) (store.Ticket, bool) {
	run := rep.FixRun
	for range maxMoves {
		if run == 0 {
			return store.Ticket{}, false
		}
		t, err := st.GetTicket(ctx, run, rep.Fix)
		if err != nil {
			return store.Ticket{}, false
		}
		if t.State != scheduler.StateMoved {
			return t, true
		}
		run = t.MovedTo
	}
	return store.Ticket{}, false
}

// repairLine is the epic page's line for rep while its base is red: since
// which merge, and the fix, or where deciding on it stands. handed is why
// the fix no longer holds its repo, when it does not.
func repairLine(rep baseRepair, handed string) string {
	fix := fmt.Sprintf("drafted, waiting for decision %d", rep.DecisionID)
	switch {
	case rep.Fix != "" && handed != "":
		fix = rep.Fix + ", " + handed
	case rep.Fix != "":
		fix = rep.Fix
	case rep.Outcome != "":
		fix = "none, " + rep.Outcome
	case rep.Draft == nil:
		fix = fmt.Sprintf("none proposed, decision %d asks a person", rep.DecisionID)
	}
	return fmt.Sprintf("%s: %s is red since %s, fix: %s", rep.Repo, rep.Base, rep.Merge, fix)
}

// repairLines are the epic page's lines for the repairs under way of the
// bases its runs merged into, each while that base is still red.
func (b *backend) repairLines(ctx context.Context, bases []watchedBase) []string {
	if b.cfg.PRs == nil {
		return nil
	}
	reps, err := readRepairs(ctx, b.st)
	if err != nil {
		b.cfg.Log.Warn("read afm's repairs of red bases", "err", err)
		return nil
	}
	var out []string
	for _, w := range bases {
		rep, ok := openRepair(reps, w)
		if !ok {
			continue
		}
		prs, err := b.cfg.PRs(w.Repo)
		if err != nil {
			continue
		}
		if b.baseRed(ctx, w.Repo, w.Base, prs) != "" {
			out = append(out, repairLine(rep, handedOver(ctx, b.st, rep)))
		}
	}
	return out
}

// behindFix says whether w's pull request is posted for approval after a
// fix ticket of its repo's red base: until the fix's own pull request is
// posted or its ticket is done, others in that repo wait, unless a person
// took the fix over or released the wait.
func (b *backend) behindFix(ctx context.Context, reps []baseRepair, w prWait) bool {
	for _, rep := range reps {
		if rep.Ended || rep.Fix == "" || rep.Fix == w.o.ticket.Key || !strings.EqualFold(rep.Repo, w.o.repo()) || handedOver(ctx, b.st, rep) != "" {
			continue
		}
		if !b.fixPosted(ctx, rep) {
			return true
		}
	}
	return false
}

// fixPosted says whether rep's fix ticket was posted for approval, or is
// done.
func (b *backend) fixPosted(ctx context.Context, rep baseRepair) bool {
	if rep.FixRun == 0 {
		return false
	}
	t, err := b.st.GetTicket(ctx, rep.FixRun, rep.Fix)
	if err == nil && t.State == scheduler.StateDone {
		return true
	}
	waits, err := b.st.PRWaits(ctx, rep.FixRun)
	if err != nil {
		b.cfg.Log.Warn("read the fix ticket's pull request wait", "run", rep.FixRun, "ticket", rep.Fix, "err", err)
		return false
	}
	return waits[rep.Fix].Notified
}
