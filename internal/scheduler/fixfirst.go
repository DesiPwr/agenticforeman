package scheduler

import "context"

// Fix rounds on open pull requests go first. A CI or review fix
// round is the work closest to a merge, but it is read once a poll while
// ready tickets are listed on every pass, so a builder that came free was
// taken by a new ticket before the waiting round could ask for it. New
// work now leaves one conductor builder for each fix round waiting for one.

// Where a fix round's wait for a builder came from, each cleared by its own
// read of the pull request.
const (
	fixFromCI      = "ci"
	fixFromChanges = "changes"
)

// queueFix records whether the fix round from source on key waits for a
// builder. A round that waits for anything else (room, a merge under way)
// keeps no builder back.
func (l *loop) queueFix(source, key string, noBuilder bool) {
	if !noBuilder {
		l.unqueueFix(source, key)
		return
	}
	if l.fixQueued[key] == nil {
		l.fixQueued[key] = map[string]bool{}
	}
	l.fixQueued[key][source] = true
}

// unqueueFix forgets the fix round from source on key waiting for a
// builder, and reports whether it did.
func (l *loop) unqueueFix(source, key string) bool {
	was := l.fixQueued[key][source]
	delete(l.fixQueued[key], source)
	if len(l.fixQueued[key]) == 0 {
		delete(l.fixQueued, key)
	}
	return was
}

// fixesWaitingForABuilder counts the open pull requests whose fix round
// waits for a conductor builder, forgetting those no longer open.
func (l *loop) fixesWaitingForABuilder() int {
	for key := range l.fixQueued {
		if _, open := l.waiting[key]; !open {
			delete(l.fixQueued, key)
		}
	}
	return len(l.fixQueued)
}

// conductorFreeForNew is how many conductor builders new work (a ready
// ticket or a retry) may take: those free less one for each fix round
// waiting for one.
func (s *Scheduler) conductorFreeForNew(l *loop) int {
	return max(s.scale.capacity(RoleBuilder)-l.conductorBuilding()-l.fixesWaitingForABuilder(), 0)
}

// roomOnConductor is startReady's capacity check for a ticket the
// conductor builds. No room for it is none for the ones after it there,
// so those are not checked again in the pass; one placed on a worker may
// still start, as a worker's checks were made on its figures as it was
// placed. A weekly-cap stop is no wait: it sets l.stopErr, and mayStart
// then starts nothing more in the pass.
func (s *Scheduler) roomOnConductor(ctx context.Context, l *loop, ps *startPass, key string) bool {
	if ps.noRoom || !s.roomFor(ctx, l, key) {
		ps.noRoom = true
		return false
	}
	return true
}

// grantToStart grants the ticket the surfaces it produces, giving back
// the start its capacity check counted on the conductor when it cannot
// have them.
func (s *Scheduler) grantToStart(ctx context.Context, l *loop, key, worker string) bool {
	if s.grantProduced(ctx, l, key) {
		return true
	}
	if worker == "" {
		s.roomUnused(l)
	}
	return false
}

// roomUnused gives back the start a passed capacity check counted when the
// ticket or round did not start after all (its surface was leased to
// another), so the next check is not charged for a stack that never ran.
func (s *Scheduler) roomUnused(l *loop) {
	if s.d.Capacity != nil && l.starting > 0 {
		l.starting--
	}
}
