package scheduler

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/waitgraph"
)

// What one ticket waits on another for.
const (
	waitLease    = "lease"    // a lease the other holds alone
	waitSet      = "set"      // the other, in its conflict set, to stop building
	waitMerge    = "merge"    // the other's pull request to merge
	waitBlocker  = "blocker"  // the other, which the tracker says blocks it
	waitContract = "contract" // a contract the other writes, to freeze
)

// waitEdge is from waiting on to, for kind; surface is the lease's or the
// conflict set's surface, or the contract a merge waits for.
// inLine marks a merge an open pull request waits for in the merge line.
type waitEdge struct {
	from, to, kind, surface string
	inLine                  bool
}

// graphEdge is e as the wait graph records it.
func (e waitEdge) graphEdge() waitgraph.Edge {
	kind := waitgraph.Lease
	switch {
	case e.kind == waitBlocker:
		kind = waitgraph.Blocker
	case e.kind == waitContract:
		kind = waitgraph.Contract
	case e.kind == waitMerge && e.inLine:
		kind = waitgraph.Line
	case e.kind == waitMerge:
		kind = waitgraph.Hold
	}
	return waitgraph.Edge{From: e.from, To: e.to, Kind: kind, Says: strings.TrimPrefix(e.String(), e.from+" "),
		Contract: e.kind == waitMerge && e.surface != ""}
}

// ident is ge without its words, to find the wait it came from.
func ident(ge waitgraph.Edge) waitgraph.Edge {
	ge.Says = ""
	return ge
}

// String is the wait as the person reads it.
func (e waitEdge) String() string {
	switch {
	case e.kind == waitBlocker:
		return fmt.Sprintf("%s waits for its blocker %s", e.from, e.to)
	case e.kind == waitContract:
		return fmt.Sprintf("%s waits for the %s contract %s writes to freeze", e.from, e.surface, e.to)
	case e.kind == waitLease:
		return fmt.Sprintf("%s waits for %s's lease on %s", e.from, e.to, e.surface)
	case e.kind == waitSet:
		return fmt.Sprintf("%s waits for %s: they share the surface %s", e.from, e.to, e.surface)
	case e.surface != "":
		return fmt.Sprintf("%s waits for %s to merge: it uses the %s contract %s writes", e.from, e.to, e.surface, e.to)
	}
	return fmt.Sprintf("%s waits for %s to merge", e.from, e.to)
}

// contractCycle reports whether every wait of cycle is a merge waiting for
// a contract: the merge line lets one green on the current base go first.
func contractCycle(cycle []waitEdge) bool {
	return !slices.ContainsFunc(cycle, func(e waitEdge) bool { return e.kind != waitMerge || e.surface == "" })
}

// mergeEdge is key's wait for k to merge, with the contract of k's it
// uses, if any.
func (s *Scheduler) mergeEdge(key, k string) waitEdge {
	e := waitEdge{from: key, to: k, kind: waitMerge}
	if p := s.planNow(); p != nil {
		e.surface = p.ContractOf(key, k)
	}
	return e
}

// unwindWaits runs on each poll: open pull requests that only wait let go
// of their leases on documentation, then every wait goes into one wait
// graph. A wait that would close a cycle is not added: the cycle is broken
// for the ticket nearest to merging, whose wait leaves the graph, so no
// wait lasts forever. The graph is written to the event
// log for the merge line and afm status.
func (s *Scheduler) unwindWaits(ctx context.Context, l *loop) {
	leases := s.grantedLeases(ctx)
	leases = s.releaseWaitingDocs(ctx, l, leases)
	byGraph := map[waitgraph.Edge]waitEdge{}
	g := waitgraph.New()
	for _, e := range s.waitEdges(ctx, l, leases) {
		if _, ok := byGraph[ident(e.graphEdge())]; !ok {
			byGraph[ident(e.graphEdge())] = e
		}
		s.addWait(ctx, l, g, e, byGraph, leases)
	}
	l.graph = g
	s.saveGraph(ctx, l, g)
}

// addWait adds e to g through the wait graph's policy (waitgraph.Graph.Wait),
// the one the simulation test checks: each cycle e would close is broken
// for the wait the policy ends (breakCycle), and one afm can end no wait
// of holds e's ticket for a person.
func (s *Scheduler) addWait(ctx context.Context, l *loop, g *waitgraph.Graph, e waitEdge, byGraph map[waitgraph.Edge]waitEdge, leases []heldLease) {
	_, broken := g.Wait(e.graphEdge(), s.policy(l, byGraph))
	for _, b := range broken {
		cycle := make([]waitEdge, len(b.Cycle))
		for i, ge := range b.Cycle {
			cycle[i] = byGraph[ident(ge)]
		}
		s.breakCycle(ctx, l, cycle, byGraph[ident(b.Ended)], b.OK, leases)
	}
}

// policy is how the scheduler picks the wait of a cycle to end: the wait
// graph's (waitgraph.Nearest), by each ticket's standing, then the
// producer of what another of the cycle waits to merge, then the one
// ahead in build order.
func (s *Scheduler) policy(l *loop, byGraph map[waitgraph.Edge]waitEdge) waitgraph.Policy {
	return waitgraph.Policy{
		Standing: l.standing,
		Tiebreak: func(cycle []waitgraph.Edge, a, b waitgraph.Edge) int {
			waits := make([]waitEdge, len(cycle))
			for i, ge := range cycle {
				waits[i] = byGraph[ident(ge)]
			}
			return cmp.Or(cmp.Compare(firstIf(producerIn(waits, a.From)), firstIf(producerIn(waits, b.From))),
				cmp.Compare(s.rank(a.From), s.rank(b.From)), strings.Compare(a.From, b.From))
		},
	}
}

// EventWaitGraph is written each time the run's wait graph changes; its
// body is the graph (waitgraph.Graph.Encode). EventWaitRefused is a wait
// left out of the graph as it would close a cycle; its subject is the
// ticket that goes on, its body the cycle and why.
const (
	EventWaitGraph   = "wait_graph"
	EventWaitRefused = "wait_refused"
)

// saveGraph writes g to the event log when it changed since last written.
func (s *Scheduler) saveGraph(ctx context.Context, l *loop, g *waitgraph.Graph) {
	body := g.Encode()
	if body == l.graphSaid {
		return
	}
	if l.graphSaid == "" && body == waitgraph.New().Encode() {
		l.graphSaid = body
		return
	}
	l.graphSaid = body
	s.appendEvent(ctx, store.Event{Kind: EventWaitGraph, Body: body})
}

// WaitGraphOf is the newest wait graph of evs, a run's EventWaitGraph
// events oldest first; empty when there is none or it cannot be read.
func WaitGraphOf(evs []store.Event) *waitgraph.Graph {
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Kind != EventWaitGraph {
			continue
		}
		if g, err := waitgraph.Decode(evs[i].Body); err == nil {
			return g
		}
	}
	return waitgraph.New()
}

// heldLease is a granted lease and whether its surface allows one holder.
type heldLease struct {
	store.Lease
	ref       string
	exclusive bool
	docs      bool
}

// grantedLeases are the run's granted leases; none when they cannot be read,
// which is logged.
func (s *Scheduler) grantedLeases(ctx context.Context) []heldLease {
	if s.d.Surfaces == nil {
		return nil
	}
	sfs, err := s.d.Surfaces.ListSurfaces(ctx, s.cfg.RunID)
	if err != nil {
		s.log.Warn("read surfaces for waits", "err", err)
		return nil
	}
	ls, err := s.d.Surfaces.ListLeases(ctx, s.cfg.RunID)
	if err != nil {
		s.log.Warn("read leases for waits", "err", err)
		return nil
	}
	bySurface := map[string]store.Surface{}
	for _, sf := range sfs {
		bySurface[store.SurfaceRef(sf.Repo, sf.Name)] = sf
	}
	var out []heldLease
	for _, ls := range ls {
		if ls.State != store.LeaseGranted {
			continue
		}
		ref := store.SurfaceRef(ls.Repo, ls.Surface)
		sf := bySurface[ref]
		out = append(out, heldLease{Lease: ls, ref: ref, exclusive: !sf.Additive, docs: plan.DocsOnly(sf.Paths)})
	}
	return out
}

// releaseWaitingDocs releases each lease on documentation an open pull
// request holds while it only waits (to merge, for approval, for CI): a
// clash in those files is resolved by the base update when its turn comes.
// It returns the leases still granted.
func (s *Scheduler) releaseWaitingDocs(ctx context.Context, l *loop, leases []heldLease) []heldLease {
	return slices.DeleteFunc(leases, func(h heldLease) bool {
		if _, open := l.waiting[h.TicketKey]; !open || !h.docs || !h.exclusive {
			return false
		}
		reason := "its pull request only waits; documentation is not held while it waits"
		if err := s.d.Surfaces.SetLeaseState(ctx, s.cfg.RunID, h.ID, store.LeaseReleased, reason); err != nil {
			s.log.Warn("release a waiting pull request's docs lease", "ticket", h.TicketKey, "surface", h.ref, "err", err)
			return false
		}
		s.log.Info("lease released while its pull request waits", "ticket", h.TicketKey, "surface", h.ref)
		return true
	})
}

// waitEdges are what each waiting ticket waits on: a paused builder's
// claims, a ticket not yet started's conflict set, the leases on surfaces
// it produces and the merges it waits for, and the merges an open pull
// request waits for.
func (s *Scheduler) waitEdges(ctx context.Context, l *loop, leases []heldLease) []waitEdge {
	var out []waitEdge
	for _, key := range slices.Sorted(maps.Keys(l.claimWaits)) {
		for _, c := range l.claimWaits[key].waits {
			out = append(out, waitEdge{from: key, to: c.Holder, kind: waitLease, surface: store.SurfaceRef(c.Repo, c.Surface)})
		}
	}
	for _, key := range s.notStarted(l) {
		out = append(out, s.notStartedWaits(ctx, l, key, leases)...)
	}
	for _, key := range slices.Sorted(maps.Keys(l.waiting)) {
		p := s.planNow()
		if p == nil {
			break
		}
		for _, k := range s.unmergedOf(l, l.notOwnSource(key, p.MergesAfter(key))) {
			e := s.mergeEdge(key, k)
			e.inLine = true
			out = append(out, e)
		}
	}
	return out
}

// notStartedWaits are what key, not yet started, waits on: its tracker
// blockers, its conflict set, the leases on surfaces it produces, the
// merges it is held for and the contracts it waits to see frozen
func (s *Scheduler) notStartedWaits(ctx context.Context, l *loop, key string, leases []heldLease) []waitEdge {
	var out []waitEdge
	for _, b := range l.blockers[key] {
		out = append(out, waitEdge{from: key, to: b, kind: waitBlocker})
	}
	if other, surface, ok := s.startConflict(l, key); ok {
		out = append(out, waitEdge{from: key, to: other, kind: waitSet, surface: surface})
	} else if e, ok := l.firstWaits[key]; ok && !l.cycleWins[key][e.to] {
		// Behind a ticket others wait on that has not started.
		out = append(out, e)
	}
	out = append(out, s.producedWaits(ctx, key, leases)...)
	for _, k := range s.heldFor(l, key) {
		out = append(out, s.mergeEdge(key, k))
	}
	for _, c := range l.contractWaits[key] {
		out = append(out, waitEdge{from: key, to: c.producer, kind: waitContract, surface: c.surface})
	}
	return out
}

// notStarted are the tickets waiting to start, as last listed, and those
// held for a wait at this poll.
func (s *Scheduler) notStarted(l *loop) []string {
	keys := slices.Concat(slices.Collect(maps.Keys(l.waits)), slices.Collect(maps.Keys(l.awaiting)), slices.Collect(maps.Keys(l.heldWaits)))
	slices.Sort(keys)
	return slices.DeleteFunc(slices.Compact(keys), func(k string) bool {
		_, open := l.waiting[k]
		return l.inflight[k] || l.claimWaits[k] != nil || open
	})
}

// producedWaits are key's waits for another ticket holding alone a surface
// key produces.
func (s *Scheduler) producedWaits(ctx context.Context, key string, leases []heldLease) []waitEdge {
	var out []waitEdge
	for _, h := range leases {
		if !h.exclusive || h.TicketKey == key {
			continue
		}
		producers, err := s.d.Surfaces.ProducersOf(ctx, s.cfg.RunID, h.ref)
		if err != nil {
			s.log.Warn("read producers for waits", "surface", h.ref, "err", err)
			continue
		}
		if slices.Contains(producers, key) {
			out = append(out, waitEdge{from: key, to: h.TicketKey, kind: waitLease, surface: h.ref})
		}
	}
	return out
}

// breakCycle acts on e, the wait of cycle the wait graph's policy ended:
// its ticket passes the other's conflict set, the other's lease on the
// surface is released, or, for a hold until the other merges, it goes on
// without waiting for that merge, or, for a wait for a contract to freeze,
// it starts and writes its own contract. In a cycle of contract merges the merge
// line lets the first green on the current base go first, which the person
// is told. When ok is false afm could end no wait (a tracker
// blocker or a merge order only a person changes), and the cycle's first
// ticket is held for a person. The cycle and what afm did are logged, put
// in the event log and in the person's inbox, once.
func (s *Scheduler) breakCycle(ctx context.Context, l *loop, cycle []waitEdge, e waitEdge, ok bool, leases []heldLease) {
	what := "circular wait: " + cycleWords(cycle)
	// A wait one way and a tracker blocker the other that afm can end no
	// wait of only a person can settle: it is named as their decision
	// hold or a contract's merge order does, afm settles itself.
	if !ok && againstBlocker(cycle) {
		s.askCycle(ctx, cycle, what)
	}
	switch {
	case !ok:
		s.tellCycle(ctx, l, cycle[0].from, what+"; afm can end none of these waits: a tracker blocker or a merge order only a person can change, "+
			"so "+cycle[0].from+" is held for a person")
		return
	case e.kind == waitMerge && e.inLine && contractCycle(cycle):
		s.tellCycle(ctx, l, e.from, what+"; a contract cycle: the merge line lets the first of them whose CI passes on the current base merge first, "+
			"the one earlier in build order when both do")
		return
	case e.kind == waitMerge:
		if l.holdWins[e.from] == nil {
			l.holdWins[e.from] = map[string]bool{}
		}
		l.holdWins[e.from][e.to] = true
		s.tellCycle(ctx, l, e.from, fmt.Sprintf("%s; %s goes on without waiting for %s to merge: %s", what, e.from, e.to, s.whyWins(l, cycle, e.from)))
		return
	case e.kind == waitContract:
		// It starts and writes its own contract; the others wait for that
		// one as usual.
		goesPast(l.contractWins, e.from, e.to)
		s.tellCycle(ctx, l, e.from, fmt.Sprintf("%s; %s goes on without waiting for the %s contract %s writes: %s. "+
			"It starts and writes its own contract, which the others wait for as usual", what, e.from, e.surface, e.to, s.whyWins(l, cycle, e.from)))
		return
	}
	switch e.kind {
	case waitSet:
		if l.cycleWins[e.from] == nil {
			l.cycleWins[e.from] = map[string]bool{}
		}
		l.cycleWins[e.from][e.to] = true
		// One not started that kept leases across a restart lets go of
		// them, so the one passing it can take its surfaces.
		if _, kept := l.kept[e.to]; kept && !l.seen[e.to] {
			s.yieldLeases(ctx, l, e.to, "released to "+e.from+" to break a circular wait")
		}
	case waitLease:
		s.releaseTo(ctx, e, leases)
	}
	s.tellCycle(ctx, l, e.from, fmt.Sprintf("%s; %s gets the lease: %s", what, e.from, s.whyWins(l, cycle, e.from)))
}

// winner is the wait of cycle the scheduler's policy ends (policy): a
// lease or a hold before the merge line's order, then that of the one
// nearest to merging (an open green pull request, then an open one, then
// one started), then the producer's, then the one ahead
// in build order's.
func (s *Scheduler) winner(l *loop, cycle []waitEdge) (waitEdge, bool) {
	byGraph := map[waitgraph.Edge]waitEdge{}
	edges := make([]waitgraph.Edge, len(cycle))
	for i, e := range cycle {
		edges[i] = e.graphEdge()
		byGraph[ident(edges[i])] = e
	}
	w, ok := waitgraph.Nearest(edges, s.policy(l, byGraph))
	return byGraph[ident(w)], ok
}

// firstIf is 0 for true and 1 for false, so true sorts first.
func firstIf(b bool) int {
	if b {
		return 0
	}
	return 1
}

// producerIn reports whether another of the cycle waits for key to merge
// or for a contract key writes.
func producerIn(cycle []waitEdge, key string) bool {
	return slices.ContainsFunc(cycle, func(e waitEdge) bool { return (e.kind == waitMerge || e.kind == waitContract) && e.to == key })
}

func (s *Scheduler) rank(key string) int {
	p := s.planNow()
	if p == nil {
		return 0
	}
	return p.Rank(key)
}

// standing is how near key is to merging, as the wait graph ranks it.
func (l *loop) standing(key string) waitgraph.Standing {
	w, open := l.waiting[key]
	switch {
	case open && w.ci.said == EventCIPassed:
		return waitgraph.Green
	case l.nearMerge(key):
		return waitgraph.OpenPR
	case l.inflight[key], l.claimWaits[key] != nil, l.requestWaits[key] != nil:
		return waitgraph.Started
	}
	return waitgraph.NotStarted
}

func (s *Scheduler) whyWins(l *loop, cycle []waitEdge, key string) string {
	switch l.standing(key) {
	case waitgraph.Green:
		return "its pull request is open and green, so it is nearest to merging"
	case waitgraph.OpenPR:
		return "its pull request is open, so it is nearest to merging"
	case waitgraph.Started:
		return "it has started building, so it is nearer to merging"
	case waitgraph.NotStarted:
	}
	// When every ticket of the cycle produces what another waits for, as
	// in a loop of contract waits, build order decides.
	allProduce := !slices.ContainsFunc(cycle, func(e waitEdge) bool { return !producerIn(cycle, e.from) })
	if producerIn(cycle, key) && !allProduce {
		return "it produces what the others wait for"
	}
	return "it is ahead in build order"
}

// releaseTo releases the leases e waits for: e.to's on e.surface.
func (s *Scheduler) releaseTo(ctx context.Context, e waitEdge, leases []heldLease) {
	for _, h := range leases {
		if h.TicketKey != e.to || h.ref != e.surface {
			continue
		}
		reason := fmt.Sprintf("released to %s to break a circular wait", e.from)
		if err := s.d.Surfaces.SetLeaseState(ctx, s.cfg.RunID, h.ID, store.LeaseReleased, reason); err != nil {
			s.log.Warn("release a lease to break a circular wait", "ticket", e.to, "surface", e.surface, "err", err)
		}
	}
}

// tellCycle logs a cycle, writes it to the event log about key (the
// ticket that goes on, or the first of the cycle when none does) and puts
// it in the person's inbox, once a run.
func (s *Scheduler) tellCycle(ctx context.Context, l *loop, key, text string) {
	if l.cyclesTold[text] {
		return
	}
	l.cyclesTold[text] = true
	s.log.Warn(text)
	s.appendEvent(ctx, store.Event{Kind: EventWaitRefused, Subject: key, Body: text})
	if s.d.Questions == nil {
		return
	}
	m := store.Message{RunID: s.cfg.RunID, From: conductor, To: hub.Operator, Kind: store.KindInfo, Body: text}
	if _, err := s.d.Questions.SendMessage(context.WithoutCancel(ctx), m); err != nil {
		s.log.Warn("tell the person of a circular wait", "err", err)
	}
}
