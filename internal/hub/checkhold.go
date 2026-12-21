package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/checkoutput"
	"github.com/DesiPwr/agenticforeman/internal/checkrun"
)

// EventCheckHoldOverdue records afm's own fault: a check's mark was still
// holding a builder's shell commands more than checkoutput.HoldGrace past
// the check's timeout, so afm released it.
const EventCheckHoldOverdue = "check_hold_overdue"

// HoldOverdue is the body of a check_hold_overdue event.
type HoldOverdue struct {
	Fault   string              `json:"fault"`
	Agent   string              `json:"agent"`
	Ticket  string              `json:"ticket"`
	Check   checkoutput.Running `json:"check"`
	HeldFor time.Duration       `json:"held_for"`
}

// beforeCommand looks at the worktree before a builder's shell command, so
// its post hook can tell what the command wrote, and holds the command while
// a check runs there: neither could tell the command's writes from the
// check's. A check whose result was delivered holds nothing, nor does one
// past its timeout, which is logged as afm's own fault. A look that fails
// otherwise leaves the command be: it only means its writes go unrecorded.
func (s *Server) beforeCommand(ctx context.Context, root string, in HookInput) (HookOutput, bool) {
	if !s.builderCommand(in) {
		return HookOutput{}, false
	}
	ended := func(m checkoutput.Running) bool {
		ok, err := checkEnded(ctx, s.st, s.id.RunID, s.id.Ticket, m)
		return err == nil && ok
	}
	overdue, err := s.tree().beforeCommand(ctx, root, s.command(in), ended)
	for _, m := range overdue {
		_ = s.appendEvent(ctx, EventCheckHoldOverdue, s.id.Ticket, HoldOverdue{Fault: "afm", Agent: s.id.Agent,
			Ticket: s.id.Ticket, Check: m, HeldFor: time.Since(m.Started).Round(time.Second)})
	}
	var running *checkoutput.CheckRunningError
	if !errors.As(err, &running) || ended(running.Running) {
		return HookOutput{}, false
	}
	return deny(fmt.Sprintf("afm held this command: %v, and anything a command writes meanwhile could be taken for the "+
		"check's output. Run the command again once the check has finished.", running)), true
}

// checkEnded reports whether the check mark m names is over as the run's
// record has it: its request, or a request of the same check that ended
// after m started, finished and had its result delivered. Nothing that
// check does can still be in the worktree then, so its mark, such as one a
// conductor that died mid-check left behind, holds no command.
func checkEnded(ctx context.Context, st checkrun.Lister, runID int64, key string, m checkoutput.Running) (bool, error) {
	evs, err := st.ListSubjectEvents(ctx, runID, key, checkrun.EventFinished, checkrun.EventDelivered)
	if err != nil {
		return false, fmt.Errorf("read check results of %s: %w", key, err)
	}
	delivered := map[int64]bool{}
	var results []checkrun.Result
	for _, e := range evs {
		var res checkrun.Result
		if json.Unmarshal([]byte(e.Body), &res) != nil || res.Request == 0 {
			continue
		}
		if e.Kind == checkrun.EventDelivered {
			delivered[res.Request] = true
			continue
		}
		results = append(results, res)
	}
	for _, res := range results {
		if !delivered[res.Request] {
			continue
		}
		if res.Request == m.Request || (res.Name == m.Check && !res.At.Add(res.Took).Before(m.Started)) {
			return true, nil
		}
	}
	return false, nil
}
