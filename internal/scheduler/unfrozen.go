package scheduler

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// unfrozenWait is what a consumer waits for across the surfaces it consumes
// that have no frozen contract. held, when set, is why no way forward is
// left for one of them; contract lists those that may still freeze, and
// merge the producers whose open pull requests it waits for. With none of
// them every producer merged, and the consumer builds against the base.
// on are the producers each contract waits on, for the wait graph, and
// notes why a producer it waits on is itself held.
type unfrozenWait struct {
	held     string
	contract []string
	merge    []string
	on       []contractWait
	notes    []heldProducer
}

// contractWait is a consumer's wait for the contract on surface that
// producer writes to freeze.
type contractWait struct {
	producer, surface string
}

// heldProducer is a producer of surface held for a wait of its own, and
// that wait as a person reads it.
type heldProducer struct {
	producer, surface, why string
}

// producer states, as producerState reports them.
const (
	producerMayBuild  = iota // building, or may still build and freeze a contract
	producerOpen             // finished, its pull request open
	producerMerged           // finished, its pull request merged
	producerWontBuild        // will not build or merge in this run
	producerHeld             // not started: itself waits for a blocker or a contract
)

// contractsFrozen reports whether the ticket may start as far as the
// surfaces it consumes go: each has a frozen contract, or every producer of
// it merged in this run without one, so the base branch shows what they
// changed. A ticket that must wait is recorded as held once and checked
// again on every tick, since a freeze or a merge can come at any time. One
// with no way forward is held for a person. A check that fails counts as
// not frozen: the ticket waits.
func (s *Scheduler) contractsFrozen(ctx context.Context, l *loop, key string) bool {
	if s.d.Surfaces == nil {
		return true
	}
	unfrozen, err := s.d.Surfaces.UnfrozenConsumed(ctx, s.cfg.RunID, key)
	if err != nil {
		s.log.Warn("check consumed contracts", "ticket", key, "err", err)
		return false
	}
	w := unfrozenWait{}
	if len(unfrozen) > 0 {
		if w, err = s.waitFor(ctx, l, key, unfrozen); err != nil {
			s.log.Warn("check consumed contracts", "ticket", key, "err", err)
			w = unfrozenWait{contract: unfrozen}
		}
	}
	// A merge afm let key go on without, to break a circular wait, it no
	// longer waits for; the merges left go in the wait graph.
	w.merge = slices.DeleteFunc(w.merge, func(k string) bool { return l.holdWins[key][k] })
	l.contractMerges[key] = w.merge
	if w.held != "" || len(w.contract) > 0 || len(w.merge) == 0 {
		delete(l.contractMerges, key)
	}
	// A wait for a contract goes in the wait graph, on each producer of it,
	// so a loop through it is found and broken.
	l.contractWaits[key] = w.on
	if w.held != "" || len(w.contract) == 0 {
		delete(l.contractWaits, key)
	}
	switch {
	case w.held != "":
		s.setMergeWait(ctx, l, key, "")
		s.holdOrphan(ctx, l, key, w.held)
	case len(w.contract) > 0:
		s.setMergeWait(ctx, l, key, "")
		s.holdWaiting(ctx, l, key, slog.LevelInfo, contractWaitText(w), "surfaces", w.contract)
	case len(w.merge) > 0:
		why := MergeWaitText(w.merge)
		s.setMergeWait(ctx, l, key, why)
		s.holdWaiting(ctx, l, key, slog.LevelInfo, why)
	default:
		s.setMergeWait(ctx, l, key, "")
		return true
	}
	return false
}

// hasPending reports whether a proposal in pending is for surface, as the
// run shows it: repo:name in a run of several repos, the name alone in one.
func hasPending(pending []store.ContractVersion, surface string) bool {
	return slices.ContainsFunc(pending, func(cv store.ContractVersion) bool {
		return cv.Surface == surface || store.SurfaceRef(cv.Repo, cv.Surface) == surface
	})
}

// waitFor reads what the consumer waits for on each unfrozen surface. The
// consumer is not its own producer: it cannot build before the contract
// freezes, so it cannot write it either. Nothing but a merge wait is decided
// while the architect's turn runs: it may freeze a contract between reading
// what is unfrozen and what is pending, and only that turn freezes or
// refuses.
func (s *Scheduler) waitFor(ctx context.Context, l *loop, key string, unfrozen []string) (unfrozenWait, error) {
	pending, err := s.d.Surfaces.PendingContracts(ctx, s.cfg.RunID)
	if err != nil {
		return unfrozenWait{}, fmt.Errorf("read proposed contracts: %w", err)
	}
	var w unfrozenWait
	for _, surface := range unfrozen {
		producers, waits, err := s.writersFor(ctx, l, key, surface)
		if err != nil {
			return unfrozenWait{}, err
		}
		switch {
		case !waits:
		case hasPending(pending, surface):
			w.addContract(surface, producers)
		default:
			s.standOn(l, &w, surface, producers)
		}
	}
	slices.Sort(w.merge)
	w.merge = slices.Compact(w.merge)
	return w, nil
}

// writersFor are the producers of surface the consumer waits on, and
// whether it waits on the surface at all: not when every producer only
// adds beside it, a dropped writer will never write it, or afm
// let the consumer go on without every producer of it, to break a
// circular wait, so it builds and writes its own contract. A
// surface whose producers cannot be read back is waited on with none.
func (s *Scheduler) writersFor(ctx context.Context, l *loop, key, surface string) ([]string, bool, error) {
	producers, err := s.definers(ctx, key, surface)
	if err != nil || producers == nil {
		return nil, false, err
	}
	producers, gone := liveWriters(l, producers)
	if gone {
		return nil, false, nil
	}
	if len(producers) == 0 {
		return producers, true, nil
	}
	producers = slices.DeleteFunc(producers, func(p string) bool { return l.contractWins[key][p] })
	return producers, len(producers) > 0, nil
}

// standOn records in w what the consumer waits for on surface, from where
// its producers stand. UnfrozenConsumed lists only surfaces another ticket
// produces; one it lists with none read back waits, rather than counting
// as merged. A producer itself held may build once its own wait ends; the
// consumer's wait says why it is held.
func (s *Scheduler) standOn(l *loop, w *unfrozenWait, surface string, producers []string) {
	open, reasons, held, mayBuild := s.producersStand(l, producers)
	// A producer whose open pull request leaves the surface alone changes
	// nothing the consumer builds against: it waits for its merge no
	// longer.
	open = slices.DeleteFunc(open, func(p string) bool { return s.leavesAlone(l, p, surface) })
	switch {
	case mayBuild, len(held) > 0, len(producers) == 0:
		w.addContract(surface, producers)
		for _, h := range held {
			h.surface = surface
			w.notes = append(w.notes, h)
		}
	case len(open) > 0:
		w.merge = append(w.merge, open...)
	case l.brokering:
		w.contract = append(w.contract, surface)
	case len(reasons) > 0 && w.held == "":
		w.held = fmt.Sprintf("it consumes %s, which has no frozen contract, and no producer of it will freeze one or merge in this run: %s",
			surface, strings.Join(reasons, "; "))
	}
}

// otherProducers are the surface's producers but the consumer itself.
func (s *Scheduler) otherProducers(ctx context.Context, key, surface string) ([]string, error) {
	producers, err := s.d.Surfaces.ProducersOf(ctx, s.cfg.RunID, surface)
	if err != nil {
		return nil, fmt.Errorf("producers of %s: %w", surface, err)
	}
	return slices.DeleteFunc(producers, func(p string) bool { return p == key }), nil
}

// definers are the surface's other producers the consumer waits on. For a
// pair the plan knows, those its one rule has it wait on (HoldsContract),
// which the inbox and afm merge read too, so a ticket that
// starts here is not refused there; for any other, all but those it
// overlaps additively. It is nil when
// none holds it; a surface whose producers cannot be read back keeps an
// empty, non-nil list, so its consumer waits.
func (s *Scheduler) definers(ctx context.Context, key, surface string) ([]string, error) {
	producers, err := s.otherProducers(ctx, key, surface)
	if err != nil {
		return nil, err
	}
	p := s.planNow()
	if p == nil || len(producers) == 0 {
		return append([]string{}, producers...), nil
	}
	// A pair the plan does not know, as a producer it holds for a person,
	// is judged by the store as before.
	held := func(o string) bool {
		if holds, decided := p.HoldsContract(key, o, surface); decided {
			return holds
		}
		return !p.Additive(key, o, surface)
	}
	out := slices.DeleteFunc(producers, func(o string) bool { return !held(o) })
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// addContract records that the consumer waits for surface's contract, on
// each of its producers.
func (w *unfrozenWait) addContract(surface string, producers []string) {
	w.contract = append(w.contract, surface)
	for _, p := range producers {
		w.on = append(w.on, contractWait{producer: p, surface: surface})
	}
}

// contractWaitText is why a consumer waits for frozen contracts, naming
// why each producer it waits on is itself held, if any is: "waits for a
// frozen contract on api: DEV-1, which writes it, waits for its blocker
// DEV-9".
func contractWaitText(w unfrozenWait) string {
	why := "waits for a frozen contract on " + strings.Join(w.contract, ", ")
	if len(w.notes) == 0 {
		return why
	}
	notes := make([]string, len(w.notes))
	for i, h := range w.notes {
		it := "it"
		if len(w.contract) > 1 {
			it = h.surface
		}
		notes[i] = fmt.Sprintf("%s, which writes %s, %s", h.producer, it, h.why)
	}
	return why + ": " + strings.Join(notes, "; ")
}

// contractSurfaces are the surfaces of waits, each once, in order.
func contractSurfaces(waits []contractWait) []string {
	var out []string
	for _, w := range waits {
		if !slices.Contains(out, w.surface) {
			out = append(out, w.surface)
		}
	}
	return out
}

// producersStand sorts a surface's producers: those with an open pull
// request, why each that will not build or merge will not, why each held
// for a wait of its own is held, and whether any may still build. Those
// that merged are in none of the lists.
func (s *Scheduler) producersStand(l *loop, producers []string) (open, reasons []string, held []heldProducer, mayBuild bool) {
	for _, p := range producers {
		state, why := s.producerState(l, p)
		switch state {
		case producerMayBuild:
			mayBuild = true
		case producerOpen:
			open = append(open, p)
		case producerWontBuild:
			reasons = append(reasons, p+" "+why)
		case producerHeld:
			held = append(held, heldProducer{producer: p, why: why})
		}
	}
	return open, reasons, held, mayBuild
}

// producerState says where a producer stands in this run and, for one that
// will not build or merge, why: its pull request closed unmerged, it
// stalled, it is not ready (including one built in an earlier run), or it
// is held by the plan or for a person. One waiting on a blocker, or for a
// contract of its own to freeze, is held, with why: it builds only once
// that wait ends, so it does not count as one that may still build
// or a retry to start, may still build.
func (s *Scheduler) producerState(l *loop, key string) (int, string) {
	_, open := l.waiting[key]
	switch {
	case l.merged[key]:
		return producerMerged, ""
	case open:
		return producerOpen, ""
	case l.inflight[key], l.stalls[key] != nil, l.retries[key] != nil:
		return producerMayBuild, ""
	case l.blocked[key]:
		return producerHeld, BlockerWaitText(l.blockers[key])
	case len(l.contractWaits[key]) > 0:
		return producerHeld, "waits for a frozen contract on " + strings.Join(contractSurfaces(l.contractWaits[key]), ", ")
	case l.closed[key]:
		return producerWontBuild, "had its pull request closed unmerged"
	case l.left[key]:
		return producerWontBuild, "stalled"
	}
	if _, ok := l.known[key]; !ok {
		return producerWontBuild, "is not ready to build in this run"
	}
	if why, held := s.planHold(key); held {
		return producerWontBuild, "is held by the plan: " + why
	}
	if l.seen[key] {
		return producerWontBuild, "is held for a person"
	}
	return producerMayBuild, ""
}

// holdOrphan holds a consumer that would otherwise wait forever for a person,
// with why, and says so on the ticket.
func (s *Scheduler) holdOrphan(ctx context.Context, l *loop, key, why string) {
	l.seen[key], l.orphans[key] = true, true
	s.save(ctx, store.Ticket{Key: key, State: StateHeld})
	s.log.Warn("held for a person", "ticket", key, "reason", why)
	if err := s.d.Tracker.Comment(context.WithoutCancel(ctx), key, "afm is holding this ticket for a person: "+why+
		". Freeze a contract for it, or change the plan, then run afm again."); err != nil {
		s.log.Warn("comment", "ticket", key, "err", err)
	}
}

// builtOnBase are the surfaces the ticket consumes that it builds against as
// they are on the base branch, each with its producers: it started with no
// frozen contract for them, so every producer merged without one.
func (s *Scheduler) builtOnBase(ctx context.Context, key string) ([]baseSurface, error) {
	if s.d.Surfaces == nil {
		return nil, nil
	}
	unfrozen, err := s.d.Surfaces.UnfrozenConsumed(ctx, s.cfg.RunID, key)
	if err != nil {
		return nil, fmt.Errorf("read the unfrozen surfaces %s consumes: %w", key, err)
	}
	dropped, err := s.droppedTickets(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]baseSurface, 0, len(unfrozen))
	for _, surface := range unfrozen {
		producers, err := s.definers(ctx, key, surface)
		if err != nil {
			return nil, err
		}
		// One it overlaps additively is not built on a merge: it settles at
		// its own merge instead.
		if producers == nil {
			continue
		}
		bs := baseSurface{Name: surface}
		for _, p := range producers {
			if dropped[p] {
				bs.Dropped = append(bs.Dropped, p)
			} else {
				bs.Producers = append(bs.Producers, p)
			}
		}
		out = append(out, bs)
	}
	return out, nil
}
