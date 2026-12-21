package conductor

import (
	"context"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// Hand grants g's ticket to machine under a new lease and waits for the
// worker's result, then ends the lease. It is the hand-off of a run that
// builds a ticket placed on a worker as the conductor's own job
// (scheduler.Remote): the conductor runs the checks and review itself once
// the worker has built. The grant waits at this desk, the one a worker
// asks over the link, so one desk holds every grant. A lease
// taken back ends it with ErrLeaseRevoked; ctx ending takes the lease back.
// A machine not online, as a placement read before it went offline or was
// paused may choose, is refused at once and leased nothing, so the ticket
// is placed again rather than waiting for the machine to return.
func (d *Desk) Hand(ctx context.Context, machine string, g workerproto.WorkGrant) (workerproto.Result, error) {
	m, err := d.st.MachineByName(ctx, machine)
	if err != nil {
		return workerproto.Result{}, fmt.Errorf("hand %s to %s: %w", g.Ticket.Key, machine, err)
	}
	if m.State != store.MachineOnline {
		return workerproto.Result{}, errNotHeld("hand %s to %s: %s is %s, not online; the worker never took it", g.Ticket.Key, machine, machine, m.State)
	}
	l, err := d.st.GrantMachineLease(ctx, store.MachineLease{RunID: g.Run, Ticket: g.Ticket.Key, MachineID: m.ID})
	if err != nil {
		return workerproto.Result{}, fmt.Errorf("hand %s to %s: %w", g.Ticket.Key, machine, err)
	}
	g.Lease = l.ID
	if g.Task == "" {
		g.Task = workerproto.TaskBuild
	}
	d.record(ctx, g.Run, g.Ticket.Key, EventGranted, grantedBody{Machine: machine, Lease: l.ID, Task: g.Task,
		Why: fmt.Sprintf("%s was placed on %s, which the conductor hands it to", g.Ticket.Key, machine)})
	res, err := d.handOver(ctx, machine, g)
	if err != nil {
		return res, err
	}
	if err := d.st.RevokeMachineLease(context.WithoutCancel(ctx), l.ID, "finished: "+res.Outcome); err != nil {
		d.cfg.Log.Warn("end a handed ticket's lease", "ticket", g.Ticket.Key, "lease", l.ID, "err", err)
	}
	return res, nil
}
