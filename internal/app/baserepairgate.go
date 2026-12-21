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
// none. A fix never waits for itself or another repo's fix.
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
		if rep.Ended || rep.Fix == "" || rep.Fix == key || !strings.EqualFold(rep.Repo, repo) {
			continue
		}
		return fmt.Sprintf("waits for the fix %s: %s of %s is red since %s, and its fix builds first", rep.Fix, rep.Base, rep.Repo, rep.Merge), nil
	}
	return "", nil
}

// repairLine is the epic page's line for rep while its base is red: since
// which merge, and the fix, or where deciding on it stands.
func repairLine(rep baseRepair) string {
	fix := fmt.Sprintf("drafted, waiting for decision %d", rep.DecisionID)
	switch {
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
			out = append(out, repairLine(rep))
		}
	}
	return out
}

// behindFix says whether w's pull request is posted for approval after a
// fix ticket of its repo's red base: until the fix's own pull request is
// posted or its ticket is done, others in that repo wait.
func (b *backend) behindFix(ctx context.Context, reps []baseRepair, w prWait) bool {
	for _, rep := range reps {
		if rep.Ended || rep.Fix == "" || rep.Fix == w.o.ticket.Key || !strings.EqualFold(rep.Repo, w.o.repo()) {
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
