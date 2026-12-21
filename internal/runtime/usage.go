package runtime

import (
	"context"
	"log/slog"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Starter starts agent turns. claudecli.Runner is one.
type Starter interface {
	Start(ctx context.Context, req Request) (Result, error)
}

// Metered records the use of each turn a Starter runs outside a driver, as
// the planner's architect does, so the run's usage counts it too.
type Metered struct {
	rt    Starter
	st    *store.Store
	runID int64
	log   *slog.Logger
}

// NewMetered wraps rt so its turns are recorded under runID. A nil log
// discards the warnings of a failed record.
func NewMetered(rt Starter, st *store.Store, runID int64, log *slog.Logger) *Metered {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Metered{rt: rt, st: st, runID: runID, log: log}
}

// Start runs the turn and records what it used, failed or not.
func (m *Metered) Start(ctx context.Context, req Request) (Result, error) {
	res, err := m.rt.Start(ctx, req)
	recordUsage(ctx, m.st, m.runID, m.log, req.Agent, res)
	return res, err //nolint:wrapcheck // runtime errors say what failed
}

// recordUsage stores what a turn used, by the agent's role and ticket. It
// runs for failed and cancelled turns too, since those were paid for, and a
// failed write is logged rather than ending the turn, as for events.
func recordUsage(ctx context.Context, st *store.Store, runID int64, log *slog.Logger, a Agent, res Result) {
	if res.Tokens.IsZero() {
		return
	}
	_, err := st.RecordTurnUsage(context.WithoutCancel(ctx), store.TurnUsage{
		RunID: runID, Role: a.Role, Agent: a.Name, Ticket: a.Ticket, Session: res.SessionID, Tokens: res.Tokens,
	})
	if err != nil {
		log.Warn("record turn usage", "agent", a.Name, "role", a.Role, "err", err)
	}
}
