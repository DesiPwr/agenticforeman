package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// stackView is a ticket's stack as its events tell it: the last status, and
// the latest result of each command run in it, in the order each was first
// run. ok is false for a ticket whose stack afm never started.
type stackView struct {
	status sandbox.StackStatus
	checks []api.StackCheck
	ok     bool
}

func readStack(evs []store.Event) (stackView, error) {
	var v stackView
	for _, e := range evs {
		switch e.Kind {
		case sandbox.EventStack:
			if err := json.Unmarshal([]byte(e.Body), &v.status); err != nil {
				return stackView{}, fmt.Errorf("read stack event %d: %w", e.ID, err)
			}
			v.ok = true
		case sandbox.EventStackCheck:
			var rc sandbox.CheckRun
			if err := json.Unmarshal([]byte(e.Body), &rc); err != nil {
				return stackView{}, fmt.Errorf("read stack check event %d: %w", e.ID, err)
			}
			c := api.StackCheck{Name: rc.Name, Command: rc.Command, By: rc.By, Passed: rc.Passed, Exit: rc.Exit,
				Output: rc.Output, Took: rc.Took, At: rc.At}
			if i := slices.IndexFunc(v.checks, func(x api.StackCheck) bool { return x.Name == c.Name }); i >= 0 {
				v.checks[i] = c
			} else {
				v.checks = append(v.checks, c)
			}
		}
	}
	return v, nil
}

// stackName gives the gate the name of a ticket's stack as it is now, as
// sandbox.CurrentStack names it. A stack that is down, or whose events
// cannot be read, has none.
func stackName(st *store.Store, runID int64, log *slog.Logger) func(ctx context.Context, key string) string {
	return func(ctx context.Context, key string) string {
		evs, err := st.ListSubjectEvents(ctx, runID, key, sandbox.EventStack)
		if err != nil {
			if log != nil {
				log.Warn("read a ticket's stack", "ticket", key, "err", err)
			}
			return ""
		}
		return sandbox.CurrentStack(sandbox.StackEvents(evs))
	}
}

// ticketStack reads a ticket's stack, with the memory its containers used
// at the run's last resource sample. A run with no sample yet shows none.
// ok is false for a ticket whose stack afm never started.
func (b *backend) ticketStack(ctx context.Context, runID int64, key string) (api.TicketStack, bool, error) {
	v, err := b.stackOf(ctx, runID, key)
	if err != nil {
		return api.TicketStack{}, false, err
	}
	if !v.ok {
		return api.TicketStack{}, false, nil
	}
	out := api.TicketStack{Project: v.status.Project, Health: v.status.Health, Reason: v.status.Reason, Checks: v.checks}
	ss, err := b.samples(ctx, runID)
	if err != nil {
		return api.TicketStack{}, false, err
	}
	if len(ss) > 0 {
		for _, tu := range ss[len(ss)-1].Tickets {
			if tu.Ticket == key {
				out.MemoryBytes = tu.Stack.MemoryBytes
			}
		}
	}
	return out, true, nil
}

func (b *backend) stackOf(ctx context.Context, runID int64, key string) (stackView, error) {
	evs, err := b.st.ListSubjectEvents(ctx, runID, key, sandbox.EventStack, sandbox.EventStackCheck)
	if err != nil {
		return stackView{}, err //nolint:wrapcheck // store errors say what failed
	}
	return readStack(evs)
}

// withStacks adds each sampled ticket's stack health and in-stack checks as
// they stand now. The checks' output stays on the ticket's own read.
func (b *backend) withStacks(ctx context.Context, s api.Sample) (api.Sample, error) {
	tickets := slices.Clone(s.Tickets)
	for i, tu := range tickets {
		v, err := b.stackOf(ctx, s.RunID, tu.Ticket)
		if err != nil {
			return api.Sample{}, err
		}
		if !v.ok {
			continue
		}
		tu.StackHealth, tu.StackReason = v.status.Health, v.status.Reason
		for _, c := range v.checks {
			c.Output = ""
			tu.StackChecks = append(tu.StackChecks, c)
		}
		tickets[i] = tu
	}
	s.Tickets = tickets
	return s, nil
}
