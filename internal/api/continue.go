package api

import (
	"context"
	"fmt"
	"net/http"
)

// Continuer is a Backend that can continue a stopped run where it was: its
// open pull requests go on waiting, tickets that were building resume in
// their sessions, and nothing is rebuilt. A run already running, finished,
// or started without its options kept is refused with an error wrapping
// ErrConflict.
type Continuer interface {
	ContinueRun(ctx context.Context, run RunRef, o ContinueOptions) (Run, error)
}

// ContinueOptions are capacity settings a continued run takes in place of
// those it started with, as afm run --continue's flags give them. Each left
// nil keeps the run's own; zero is the default, as on a new run.
type ContinueOptions struct {
	Builders      *int     `json:"builders,omitempty"`
	MaxSandbox    *int     `json:"max_sandbox,omitempty"`
	LoadCap       *float64 `json:"load_cap,omitempty"`
	MemoryFloorMB *int     `json:"memory_floor_mb,omitempty"`
	CPUIdleFloor  *float64 `json:"cpu_idle_floor,omitempty"`
}

// Apply returns o with each setting c gives in place of its own.
func (c ContinueOptions) Apply(o RunOptions) RunOptions {
	set := func(dst *int, v *int) {
		if v != nil {
			*dst = *v
		}
	}
	setFloat := func(dst *float64, v *float64) {
		if v != nil {
			*dst = *v
		}
	}
	set(&o.Builders, c.Builders)
	set(&o.MaxSandbox, c.MaxSandbox)
	set(&o.MemoryFloorMB, c.MemoryFloorMB)
	setFloat(&o.LoadCap, c.LoadCap)
	setFloat(&o.CPUIdleFloor, c.CPUIdleFloor)
	if c.CPUIdleFloor != nil {
		o.CPUIdleFloorOff = *c.CPUIdleFloor == 0
	}
	return o
}

// Validate refuses capacity no run could use, as a new run's are refused.
func (c ContinueOptions) Validate() error {
	if c.Builders != nil && *c.Builders < 0 {
		return invalid("--builders must not be negative, not %d", *c.Builders)
	}
	return c.Apply(RunOptions{}).validateCapacity()
}

func (s *Server) continueRun(w http.ResponseWriter, r *http.Request) {
	cb, ok := s.b.(Continuer)
	if !ok {
		s.answer(w, nil, fmt.Errorf("this server cannot continue runs: %w", ErrNotFound))
		return
	}
	var o ContinueOptions
	if !decodeStrict(w, r, &o) {
		return
	}
	if err := o.Validate(); err != nil {
		s.answer(w, nil, err)
		return
	}
	withRun(w, r.PathValue("run"), func(run RunRef) {
		got, err := cb.ContinueRun(r.Context(), run, o)
		s.answer(w, got, err)
	})
}

// AddTicketsOptions are tickets a person adds to a run by hand, outside
// its plan or its epic; By is who adds them (the UI's name when empty).
// First marks them first in the run too.
type AddTicketsOptions struct {
	Tickets []string `json:"tickets"`
	By      string   `json:"by,omitempty"`
	First   bool     `json:"first,omitempty"`
}

// TicketAdder is a Backend that can add tickets to a run by hand: a running
// run places each in its plan at its next poll and builds it, and a stopped
// one does once continued. A run whose plan is not approved yet is refused
// with an error wrapping ErrConflict.
type TicketAdder interface {
	AddRunTickets(ctx context.Context, run RunRef, o AddTicketsOptions) (Run, error)
}

func (s *Server) addRunTickets(w http.ResponseWriter, r *http.Request) {
	ta, ok := s.b.(TicketAdder)
	if !ok {
		s.answer(w, nil, fmt.Errorf("this server cannot add tickets to runs: %w", ErrNotFound))
		return
	}
	var o AddTicketsOptions
	if !decode(w, r, &o) {
		return
	}
	keys, err := CleanTickets(o.Tickets)
	if err == nil && len(keys) == 0 {
		err = fmt.Errorf("name a ticket to add: %w", ErrInvalid)
	}
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	o.Tickets, o.By = keys, who(r, o.By)
	withRun(w, r.PathValue("run"), func(run RunRef) {
		got, err := ta.AddRunTickets(r.Context(), run, o)
		s.answer(w, got, err)
	})
}

// AddRunTickets adds tickets to a run by hand.
func (c *Client) AddRunTickets(ctx context.Context, run RunRef, o AddTicketsOptions) (Run, error) {
	var r Run
	return r, c.do(ctx, http.MethodPost, "/runs/"+run.String()+"/tickets", nil, o, &r)
}

// ContinueRun continues a stopped run where it was, with any capacity o
// changes.
func (c *Client) ContinueRun(ctx context.Context, run RunRef, o ContinueOptions) (Run, error) {
	var r Run
	return r, c.do(ctx, http.MethodPost, "/runs/"+run.String()+"/continue", nil, o, &r)
}
