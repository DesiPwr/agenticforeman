package sandbox

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// runSetupChecks runs the stack's setup checks in sb, in order, each
// recorded as a stack check by afm. A failed one is logged and the rest
// still run: the stack is up, and the review gate runs setup again on the
// builder's commit, where a failure goes back to the builder.
func (m *Manager) runSetupChecks(ctx context.Context, sb Sandbox) {
	if m.cfg.Stack.Runner == nil {
		return
	}
	timeout := m.cfg.Stack.CheckTimeout
	if timeout <= 0 {
		timeout = 30 * time.Minute
	}
	for _, c := range m.cfg.Stack.SetupChecks {
		rc, err := m.StackCheck(ctx, sb.Key, "in-stack: "+c, c, "afm", timeout)
		switch {
		case err != nil:
			m.log.Warn("run a setup check in a new stack", "ticket", sb.Key, "check", c, "err", err)
		case !rc.Passed:
			m.log.Warn("a setup check failed in a new stack", "ticket", sb.Key, "check", c, "output", rc.Output)
		}
	}
}

// StackEvent is one record of a ticket's stack: its event's ID, when it
// was made and the status it holds.
type StackEvent struct {
	ID     int64
	At     time.Time
	Status StackStatus
}

// StackEvents reads the stack events among evs, skipping any other kind
// and any body that does not read.
func StackEvents(evs []store.Event) []StackEvent {
	var out []StackEvent
	for _, e := range evs {
		var st StackStatus
		if e.Kind != EventStack || json.Unmarshal([]byte(e.Body), &st) != nil {
			continue
		}
		out = append(out, StackEvent{ID: e.ID, At: e.CreatedAt, Status: st})
	}
	return out
}

// CurrentStack names the stack evs leave a ticket with: its project and
// when it came up, so a stack removed, failed or brought up as another
// project, as on another machine, gets a new name, while one only stopped,
// its volumes kept, keeps its own. "" when none is up or stopped.
func CurrentStack(evs []StackEvent) string {
	name, project := "", ""
	for _, e := range evs {
		switch e.Status.Health {
		case HealthHealthy:
			if name == "" || e.Status.Project != project {
				name = fmt.Sprintf("%s, up at %s (event %d)", e.Status.Project, e.At.UTC().Format(time.RFC3339), e.ID)
				project = e.Status.Project
			}
		case HealthStopped:
		default:
			name, project = "", ""
		}
	}
	return name
}
