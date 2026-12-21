package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Tuning is what of a run's settings the scheduler itself applies while it
// builds: the role pools with max_agents, and the poll interval. The rest of
// a project's settings (timeouts, review rounds, max_sandbox) are read by
// the pieces that use them.
type Tuning struct {
	Pools Pools         `json:"pools"`
	Poll  time.Duration `json:"poll"`
}

// Events about the run's settings, with "run" as their subject.
const (
	EventSettingsApplied = "settings_applied"
	EventSettingsRefused = "settings_refused"
)

// retune reads the run's settings and applies any change: new pools from
// this tick on, and the poll interval from its next tick. Settings that fail
// the pools' checks are refused once and the run keeps what it had; a failed
// read keeps them too.
func (s *Scheduler) retune(ctx context.Context, poll *time.Ticker) {
	if s.cfg.Tune == nil {
		return
	}
	t, err := s.cfg.Tune(ctx)
	if err != nil {
		s.log.Warn("read the run's settings", "err", err)
		return
	}
	if t == s.tuned || t == s.refused {
		return
	}
	if err := checkTuning(t); err != nil {
		s.refused = t
		s.log.Warn("settings refused", "err", err)
		s.settingsEvent(ctx, EventSettingsRefused, t, err.Error())
		return
	}
	s.scale.setPools(t.Pools)
	if t.Poll != s.tuned.Poll {
		poll.Reset(t.Poll)
	}
	s.tuned, s.refused = t, Tuning{}
	s.settingsEvent(ctx, EventSettingsApplied, t, "")
}

func checkTuning(t Tuning) error {
	if t.Poll <= 0 {
		return fmt.Errorf("scheduler: a poll interval of %s is not more than zero", t.Poll)
	}
	return t.Pools.Validate()
}

func (s *Scheduler) settingsEvent(ctx context.Context, kind string, t Tuning, reason string) {
	body, _ := json.Marshal(struct {
		Tuning
		Reason string `json:"reason,omitempty"`
	}{t, reason})
	s.appendEvent(ctx, store.Event{Kind: kind, Subject: "run", Body: string(body)})
}

// setPools puts new pools in force. Each role is held between its new
// minimum and maximum; then, while the run is over max_agents, builders,
// QA and reviewers in turn give up agents down to their minimum, QA and the
// reviewer keeping one they had, which Validate leaves room for. A slot in
// use when its role shrinks is kept until it is given back: the conductor
// and Take admit only while fewer than the size are in use, so nothing new
// starts until the run is under it.
func (sc *scaler) setPools(p Pools) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	sc.pools = p
	roles := []string{RoleBuilder, RoleQA, RoleReviewer}
	for _, role := range roles {
		pool := p.pool(role)
		sc.size[role] = min(max(sc.size[role], pool.Min), pool.Max)
	}
	for _, role := range roles {
		floor := p.pool(role).Min
		if role != RoleBuilder {
			floor = max(floor, min(sc.size[role], 1))
		}
		cut := min(sc.agentsLocked()-p.MaxAgents, sc.size[role]-floor)
		if cut > 0 {
			sc.size[role] -= cut
		}
	}
	sc.held = ""
	sc.broadcast()
}
