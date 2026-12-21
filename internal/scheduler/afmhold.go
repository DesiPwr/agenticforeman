package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// What held a ticket, recorded with its stall when afm holds it, so nobody
// reads the reason's text afterwards: the step under way comes first in it,
// and the cause after.
const (
	HoldWorktree    = "worktree"    // its worktree could not be made
	HoldStack       = "stack"       // its stack would not come up
	HoldDocker      = "docker"      // Docker's daemon was out of reach
	HoldInterrupted = "interrupted" // a builder turn ended without a result
	HoldCI          = "ci"          // CI stayed red after its fix rounds
	HoldReview      = "review"      // reviewers still asked for changes after their rounds, or the review gate could not run
	HoldPerson      = "person"      // it waits on a person's decision or answer
	HoldBuilder     = "builder"     // its builder blocked or failed
	HoldMCP         = "mcp"         // a pack-named MCP server its builder or gate needed could not be reached
)

// infraHolds are the kinds afm itself caused. Nobody needs to decide these;
// building again once afm works is the answer.
var infraHolds = []string{HoldWorktree, HoldStack, HoldDocker, HoldInterrupted}

// heldAs marks an error as a hold of a kind, outranking any failure it
// wraps: CI that stays red is a CI hold even when recreating its worktree
// failed too.
type heldAs struct {
	error
	kind string
}

func (e heldAs) Unwrap() error { return e.error }

func asHold(kind string, err error) error { return heldAs{error: err, kind: kind} }

// holdKind is the kind of hold cause makes: a kind it was marked with,
// else the infrastructure failure it wraps, whatever step met it, else its
// builder's.
func holdKind(cause error) string {
	var h heldAs
	switch {
	case errors.As(cause, &h):
		return h.kind
	case errors.Is(cause, sandbox.ErrDocker):
		return HoldDocker
	case errors.Is(cause, sandbox.ErrStack):
		return HoldStack
	case errors.Is(cause, sandbox.ErrWorktree):
		return HoldWorktree
	case errors.Is(cause, runtime.ErrInterrupted):
		return HoldInterrupted
	case unanswered(cause):
		return HoldPerson
	}
	return HoldBuilder
}

// stallKind is the kind the ticket's newest stall recorded. A stall from
// before kinds were recorded has none.
func stallKind(evs []store.Event) string {
	for i := len(evs) - 1; i >= 0; i-- {
		var b stallBody
		if json.Unmarshal([]byte(evs[i].Body), &b) == nil && b.Reason != "" {
			return b.Kind
		}
	}
	return ""
}

// resumeAfmHold builds again, as an interrupted ticket is, a ticket this
// run held or stalled for an infrastructure kind, so continuing a run after
// an outage does not end at once with every ticket held. A ticket that
// waits on a request or a decision, or held for any other kind, stays held,
// as does any when the decisions cannot be read. It reports whether it
// resumed it.
func (s *Scheduler) resumeAfmHold(ctx context.Context, l *loop, t store.Ticket, c *carried, evs []store.Event) bool {
	kind := stallKind(evs)
	if t.Waits != "" || !slices.Contains(infraHolds, kind) {
		return false
	}
	open, ok := s.holdingDecisions(ctx)
	if !ok {
		return false
	}
	if _, held := decision.Holding(open, t.Key); held {
		return false
	}
	s.log.Info("held for afm's own fault; building it again", "ticket", t.Key, "kind", kind)
	s.continueBuild(ctx, l, t.Key, c)
	return true
}
