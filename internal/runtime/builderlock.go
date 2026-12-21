package runtime

import (
	"context"
	"errors"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// lockBuilder takes the store's per-ticket builder lock for a builder's
// turn, so one ticket never has two builders at once, and returns
// the request with its session and process recorded on the lock as the
// runtime names them, and the func that frees it. Any other agent's turn
// takes no lock. A ticket with a builder running is refused, logged with
// both sessions.
func (d *Driver) lockBuilder(ctx context.Context, req Request) (Request, func(), error) {
	a := req.Owner
	if a.Role != hub.RoleBuilder || a.Ticket == "" {
		return req, func() {}, nil
	}
	b, err := d.takeBuilder(ctx, store.Builder{TicketKey: a.Ticket, RunID: d.cfg.RunID, Session: req.SessionID, Dir: req.Dir})
	if err != nil {
		var held *store.BuilderHeldError
		if errors.As(err, &held) {
			d.log.Error("refused a second builder for the ticket: one is running", "ticket", a.Ticket,
				"running_session", held.Running.Session, "running_pid", held.Running.PID,
				"refused_session", req.SessionID, "dir", req.Dir)
		}
		return req, nil, fmt.Errorf("builder of %s: %w", a.Ticket, err)
	}
	// The lock outlives a cancelled turn's context: it must be freed.
	bg := context.WithoutCancel(ctx)
	return d.recordingBuilder(bg, req, b), func() {
		if err := d.st.ReleaseBuilder(bg, a.Ticket, b.Holder); err != nil {
			d.log.Warn("free the builder lock", "ticket", a.Ticket, "err", err)
		}
	}, nil
}

// takeBuilder takes the ticket's builder lock as want. A record afm cannot
// confirm runs (see BuilderRuns) refuses nothing: it is freed, logged as
// ignored, and the lock taken again, which a concurrent taker may still
// win.
func (d *Driver) takeBuilder(ctx context.Context, want store.Builder) (store.Builder, error) {
	b, err := d.st.TakeBuilder(ctx, want)
	var held *store.BuilderHeldError
	if !errors.As(err, &held) || held.Running.Holder == "" {
		return b, err //nolint:wrapcheck // lockBuilder wraps
	}
	stale := held.Running
	runs, cerr := BuilderRuns(ctx, d.procs(), stale)
	if cerr != nil {
		d.log.Warn("could not tell whether the ticket's recorded builder runs; it counts as running", "ticket", stale.TicketKey,
			"session", stale.Session, "err", cerr)
	}
	if runs {
		return b, err //nolint:wrapcheck // as above
	}
	if rerr := d.st.ReleaseBuilder(ctx, stale.TicketKey, stale.Holder); rerr != nil {
		d.log.Warn("free a builder record whose process is gone", "ticket", stale.TicketKey, "err", rerr)
		return b, err //nolint:wrapcheck // as above
	}
	d.log.Warn("ignored a builder record afm cannot confirm runs: its process is gone", "ticket", stale.TicketKey,
		"session", stale.Session, "pid", stale.PID, "dir", stale.Dir, "run", stale.RunID, "since", stale.StartedAt)
	return d.st.TakeBuilder(ctx, want) //nolint:wrapcheck // as above
}

// procs is the Processes the driver checks builders with.
func (d *Driver) procs() Processes {
	if d.cfg.Procs == nil {
		return systemProcs{}
	}
	return d.cfg.Procs
}

// recordingBuilder returns req with its process and session recorded on
// lock b as the runtime names them, before the request's own callbacks run.
func (d *Driver) recordingBuilder(ctx context.Context, req Request, b store.Builder) Request {
	update := func(session string, pid int) {
		if err := d.st.UpdateBuilder(ctx, b.TicketKey, b.Holder, session, pid); err != nil {
			d.log.Warn("record the running builder", "ticket", b.TicketKey, "err", err)
		}
	}
	onStart, onEvent := req.OnStart, req.OnEvent
	req.OnStart = func(pid int) {
		update("", pid)
		if onStart != nil {
			onStart(pid)
		}
	}
	req.OnEvent = func(ev Event) {
		if ev.Kind == EventSession && ev.SessionID != "" {
			update(ev.SessionID, 0)
		}
		if onEvent != nil {
			onEvent(ev)
		}
	}
	return req
}
