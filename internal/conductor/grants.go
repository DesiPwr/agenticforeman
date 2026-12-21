package conductor

import "time"

// What the watch over workers (internal/fleet) asks the desk about each
// lease, so a grant this desk holds is timed and taken back by what its
// worker did with it. Before, the watch asked only a second desk
// (internal/fleet's, since removed), which never held these grants:
// it timed a grant still waiting for its worker from the lease's grant and
// took it back as one it "cannot tell" about, and the ticket stalled.

// Knows is whether the desk holds lease's grant, queued or taken.
func (d *Desk) Knows(lease string) bool {
	return d.task(lease) != nil
}

// TakenAt is when lease's worker took its grant. false is a grant still
// waiting for its worker to ask, which no check-in can name yet; a lease
// the desk does not hold gives the zero time.
func (d *Desk) TakenAt(lease string) (time.Time, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	tk := d.tasks[lease]
	if tk == nil {
		return time.Time{}, true
	}
	return tk.takenAt, !tk.takenAt.IsZero()
}

// Acknowledge records that lease's worker named it in a check-in, so it
// started the build: the grant is never put back in the queue.
func (d *Desk) Acknowledge(lease string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if tk := d.tasks[lease]; tk != nil && !tk.takenAt.IsZero() {
		tk.started = true
	}
}

// Requeue puts a grant its worker took but never acknowledged back at the
// front of its machine's queue, so the worker gets it on its next ask: its
// answer was most likely lost on the way. It does so once per lease; false
// is a lease to take back instead, as its worker started it, it was put
// back before, it is still queued, or the desk does not hold it.
func (d *Desk) Requeue(machine, lease string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	tk := d.tasks[lease]
	if tk == nil || tk.machine != machine || tk.takenAt.IsZero() || tk.started || tk.requeued {
		return false
	}
	tk.requeued, tk.takenAt = true, time.Time{}
	d.forgetAnswer(lease)
	d.queue[machine] = append([]*task{tk}, d.queue[machine]...)
	d.cfg.Log.Warn("a grant its worker never acknowledged goes back in the queue", "ticket", tk.grant.Ticket.Key,
		"machine", machine, "lease", lease)
	return true
}

// startedWhy says how far lease's worker got with its grant, for a
// take-back's reason; false for a lease the desk does not hold, which it
// cannot say.
func (d *Desk) startedWhy(lease string) (string, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	tk := d.tasks[lease]
	switch {
	case tk == nil:
		return "", false
	case tk.started:
		return "the worker had started the build", true
	case !tk.takenAt.IsZero():
		return "the worker never started the build", true
	}
	return "the worker never took it", true
}
