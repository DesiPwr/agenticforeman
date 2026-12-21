package scheduler

import (
	"context"
	"errors"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
)

// maxHostRetries is how many times a plan afm retries a ticket on its own
// after a stall the build machine caused. Such a stall leaves the
// ticket's one retry for a stall of its own code: of 55 stalls on one
// machine in a week, many were checks that timed out or a stack that would
// not set up, and each waited hours for a person to resume it.
const maxHostRetries = 3

// hostField is the stall body's field naming a host-side cause, which
// counts a ticket's host-side retries across its plan's runs.
const hostField = "host"

// hostStall is a gate stall whose failing checks all failed for a
// host-side cause; its message is the gate's report.
type hostStall struct {
	cause  string
	report string
}

func (e hostStall) Error() string { return e.report }

// hostCause is the host-side cause of a stall: checks that timed out or
// were killed, or a stack whose setup failed before any test ran. Empty
// for a stall of the ticket's own code.
func hostCause(err error) string {
	var h hostStall
	switch {
	case err == nil:
		return ""
	case errors.As(err, &h):
		return h.cause
	case errors.Is(err, sandbox.ErrStack):
		return review.HostSetup
	}
	return ""
}

// gateStall is the error a gate's stalled outcome becomes: a hostStall
// when every check it stalled on failed for a host-side cause.
func gateStall(out review.Outcome) error {
	if c := out.HostCause(); c != "" {
		return hostStall{cause: c, report: out.Report()}
	}
	return errors.New(out.Report())
}

// retryHost retries a ticket after a host-side stall without the
// architect and without marking its one retry, or holds it, naming the
// cause, once it has had maxHostRetries such retries this plan.
func (s *Scheduler) retryHost(ctx context.Context, l *loop, st *stalled) {
	key := st.t.Key
	if l.stopErr != nil {
		s.holdStall(ctx, st, EventStallHeld, stoppingReason(l.stopErr))
		return
	}
	n, err := s.hostRetries(ctx, key)
	if err != nil {
		s.holdStall(ctx, st, EventStallHeld, "afm could not read how often it retried this ticket after a build-host stall: "+err.Error())
		return
	}
	if n >= maxHostRetries {
		s.holdStall(ctx, st, EventStallHeld, fmt.Sprintf("it stalled on the build host again (%s) after afm retried it %d times "+
			"for that this plan, so the host needs a look: %s", st.host, n, st.cause))
		return
	}
	l.retries[key] = st
	b := st.body()
	b.HostRetry = n + 1
	b.Decision = fmt.Sprintf("it stalled on the build host, not its code (%s), so afm retries it on its own, retry %d of %d this plan",
		st.host, n+1, maxHostRetries)
	s.stallEvent(ctx, key, EventStallRetry, b)
	s.comment(ctx, key, fmt.Sprintf("afm is retrying this ticket with a new builder: %s. This does not use its one retry.\n\n"+
		"It starts from the kept work: %s.", b.Decision, st.kept))
}

// planEventCounter counts a ticket's events across its plan's runs;
// *store.Store is one.
type planEventCounter interface {
	CountPlanEvents(ctx context.Context, runID int64, key, kind, field string) (int, error)
}

// hostRetries is how many host-side retries afm gave the ticket this plan.
// A store that cannot count them is an error, which holds the ticket
// rather than retry it without end.
func (s *Scheduler) hostRetries(ctx context.Context, key string) (int, error) {
	c, ok := s.d.Store.(planEventCounter)
	if !ok {
		return 0, errors.New("the store does not count retries across a plan")
	}
	n, err := c.CountPlanEvents(context.WithoutCancel(ctx), s.cfg.RunID, key, EventStallRetry, hostField)
	if err != nil {
		return 0, fmt.Errorf("count host-side retries of %s: %w", key, err)
	}
	return n, nil
}

// markRetried records a retry starting as the ticket's one retry this
// plan, unless it is afm's retry after a host-side stall.
func (s *Scheduler) markRetried(ctx context.Context, st *stalled) {
	if st.host != "" || st.usage {
		return
	}
	key := st.t.Key
	if err := s.d.Store.MarkTicketRetried(context.WithoutCancel(ctx), s.cfg.RunID, key); err != nil {
		s.log.Warn("record the retry", "ticket", key, "err", err)
	}
}
