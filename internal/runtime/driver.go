package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// ErrBlockingUnhandled means an agent ended with a blocking message it never
// acknowledged, after being held or reminded hub.MaxStopBlocks times. Its
// ticket stalls with the message attached; the error's text carries it.
var ErrBlockingUnhandled = errors.New("agent ended with a blocking message it did not handle")

// DriverConfig sets up a driver for one run. Needs are the capabilities the
// roles it runs require. Procs tells whether a recorded builder's process
// still runs, this system's processes unless set.
type DriverConfig struct {
	RunID int64
	Needs []Capability
	Log   *slog.Logger
	Procs Processes
}

// Driver runs agent turns on a runtime for the conductor. It writes each
// turn's events to the hub, applies the fallback for every capability the
// runtime lacks, and turns an agent that would not handle a blocking message
// into ErrBlockingUnhandled. It has the same Start and Resume as a runtime.
type Driver struct {
	rt   Runtime
	st   *store.Store
	cfg  DriverConfig
	plan Plan
	log  *slog.Logger
}

// NewDriver refuses a runtime that lacks a needed capability with no
// fallback.
func NewDriver(rt Runtime, st *store.Store, cfg DriverConfig) (*Driver, error) {
	if cfg.RunID <= 0 {
		return nil, errors.New("runtime driver: a run id is required")
	}
	plan, err := NewPlan(rt.Capabilities(), cfg.Needs)
	if err != nil {
		return nil, fmt.Errorf("runtime %s: %w", rt.Name(), err)
	}
	log := cfg.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Driver{rt: rt, st: st, cfg: cfg, plan: plan, log: log}, nil
}

// Plan returns how the driver meets each need on its runtime.
func (d *Driver) Plan() Plan { return d.plan }

// Start runs a new agent's first turn.
func (d *Driver) Start(ctx context.Context, req Request) (Result, error) {
	return d.turn(ctx, req, d.rt.Start)
}

// Resume runs the next turn of an existing session.
func (d *Driver) Resume(ctx context.Context, req Request) (Result, error) {
	return d.turn(ctx, req, d.rt.Resume)
}

type runFunc func(context.Context, Request) (Result, error)

func (d *Driver) turn(ctx context.Context, req Request, run runFunc) (Result, error) {
	// Owner says whose turn it is whether or not the agent has a hub, so
	// resource readings can name a reviewer's process too.
	req.Owner = req.Agent
	req, unlock, err := d.lockBuilder(ctx, req)
	if err != nil {
		return Result{}, err
	}
	defer unlock()
	if req.Agent.Name == "" {
		// The runtime gives any agent with an identity a hub, so it sees
		// none. Its output is still recorded, under its role and ticket,
		// so a person can read what the agent said and ran.
		req.Agent = Agent{}
		if req.Owner.Role != "" {
			req.OnEvent = d.recorder(ctx, hubless(req.Owner), req.SessionID, req.OnEvent)
		}
		res, err := run(ctx, req)
		d.record(ctx, req.Owner, res)
		return res, err
	}
	srv, err := hub.New(d.st, hub.Identity{RunID: d.cfg.RunID, Role: req.Agent.Role, Agent: req.Agent.Name, Ticket: req.Agent.Ticket})
	if err != nil {
		return Result{}, fmt.Errorf("agent %s: %w", req.Agent.Name, err)
	}
	before, err := d.st.LastEventID(ctx, d.cfg.RunID)
	if err != nil {
		return Result{}, err //nolint:wrapcheck // store errors say what failed
	}
	if d.plan.Fallback(MidTurnMessages) == NextPrompt {
		text, err := srv.Deliver(ctx)
		if err != nil {
			return Result{}, fmt.Errorf("deliver messages to %s: %w", req.Agent.Name, err)
		}
		if text != "" {
			req.Prompt = text + "\n" + req.Prompt
		}
	}
	req.OnEvent = d.recorder(ctx, req.Agent, req.SessionID, req.OnEvent)
	res, err := run(ctx, req)
	d.record(ctx, req.Agent, res)
	if err != nil {
		return res, err
	}
	if msg, gaveUp, err := srv.GaveUp(ctx, before); err != nil || gaveUp {
		return res, errors.Join(err, unhandled(gaveUp, msg))
	}
	// Without a Stop guard this is the fallback. With one it only acts when
	// the hook failed open, or a message arrived after the hook let the agent
	// stop, so it runs either way.
	return d.remind(ctx, srv, req, res)
}

func unhandled(gaveUp bool, msg string) error {
	if !gaveUp {
		return nil
	}
	return fmt.Errorf("%w: %s", ErrBlockingUnhandled, msg)
}

// remind resumes an agent that ended its turn with a blocking message open,
// reminding it of the message, up to hub.MaxStopBlocks times.
func (d *Driver) remind(ctx context.Context, srv *hub.Server, req Request, res Result) (Result, error) {
	for range hub.MaxStopBlocks {
		open, err := srv.OpenBlocking(ctx)
		if err != nil || len(open) == 0 {
			return res, err //nolint:wrapcheck // hub errors say what failed
		}
		next := req
		next.SessionID, next.Prompt, next.Brief = res.SessionID, hub.StopReason(open), ""
		before, err := d.st.LastEventID(ctx, d.cfg.RunID)
		if err != nil {
			return res, err //nolint:wrapcheck // store errors say what failed
		}
		res, err = d.rt.Resume(ctx, next)
		d.record(ctx, req.Agent, res)
		if err != nil {
			return res, err //nolint:wrapcheck // runtime errors say what failed
		}
		// The Stop hook may have held the agent until it gave up during this
		// reminder; reminding again would hold it past MaxStopBlocks.
		if msg, gaveUp, err := srv.GaveUp(ctx, before); err != nil || gaveUp {
			return res, errors.Join(err, unhandled(gaveUp, msg))
		}
	}
	open, err := srv.OpenBlocking(ctx)
	if err != nil || len(open) == 0 {
		return res, err //nolint:wrapcheck // as above
	}
	return res, fmt.Errorf("%w: %s", ErrBlockingUnhandled, hub.DescribeOpen(open))
}

func (d *Driver) record(ctx context.Context, a Agent, res Result) {
	d.saveSession(ctx, a, res.SessionID)
	recordUsage(ctx, d.st, d.cfg.RunID, d.log, a, res)
}

// saveSession records the agent's session, so a ticket's sessions can be
// listed, hubless ones included. Saving it again keeps it.
func (d *Driver) saveSession(ctx context.Context, a Agent, id string) {
	if id == "" || a.Role == "" {
		return
	}
	err := d.st.SaveSession(context.WithoutCancel(ctx), store.Session{ID: id, RunID: d.cfg.RunID, TicketKey: a.Ticket, Role: a.Role, Runtime: d.rt.Name()})
	if err != nil {
		d.log.Warn("record session", "agent", a.Name, "role", a.Role, "err", err)
	}
}

// hubless names an agent that has no hub name by its role and ticket, as
// "qa-DEV-1", for its recorded output.
func hubless(a Agent) Agent {
	a.Name = strings.TrimSuffix(a.Role+"-"+a.Ticket, "-")
	return a
}

type eventBody struct {
	Agent  string `json:"agent"`
	Ticket string `json:"ticket,omitempty"`
	Event
}

// recorder returns an OnEvent that writes each event to the run's event log,
// then calls next. A failed write is logged rather than ending the turn: the
// agent's work matters more than its trace. Each event carries the session
// it came from: the one resumed, until the runtime names it.
func (d *Driver) recorder(ctx context.Context, a Agent, session string, next func(Event)) func(Event) {
	return func(ev Event) {
		if ev.Kind == EventSession && ev.SessionID != "" && ev.SessionID != session {
			session = ev.SessionID
			d.saveSession(ctx, a, session)
		}
		body, err := json.Marshal(eventBody{Agent: a.Name, Ticket: a.Ticket, Event: ev})
		if err == nil {
			_, err = d.st.AppendEvent(ctx, store.Event{RunID: d.cfg.RunID, Kind: "agent_" + ev.Kind, Subject: a.Name, Body: string(body), Session: session})
		}
		if err != nil {
			d.log.Warn("record agent event", "agent", a.Name, "kind", ev.Kind, "err", err)
		}
		if next != nil {
			next(ev)
		}
	}
}
