package app

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// startIntake records an intake's first stage and its work as this
// server's, in one step under intakeMu, so a second start is refused and
// a status read never sees the stage without the work. Close stops the
// work; its context ends only then or with finishIntake, not with the
// caller's.
func (b *backend) startIntake(ctx context.Context, id int64, stage string) (context.Context, error) {
	b.intakeMu.Lock()
	defer b.intakeMu.Unlock()
	if _, busy := b.intakes[id]; busy {
		return nil, fmt.Errorf("%w: intake %d is already at work; follow it with afm intake status %d --follow", api.ErrConflict, id, id)
	}
	if err := b.setIntakeStage(ctx, id, stage, ""); err != nil {
		return nil, err
	}
	jobCtx, cancel := context.WithCancel(context.WithoutCancel(ctx)) //nolint:gosec // G118: finishIntake or Close calls it
	b.intakes[id] = cancel
	b.wg.Add(1)
	return jobCtx, nil
}

// finishIntake records how an intake's work ended, finished (an empty
// stage) or failed, and releases it, in one step under intakeMu.
func (b *backend) finishIntake(ctx context.Context, id int64, stage, failure string) error {
	b.intakeMu.Lock()
	defer b.intakeMu.Unlock()
	err := b.setIntakeStage(ctx, id, stage, failure)
	if cancel, ok := b.intakes[id]; ok {
		cancel()
		delete(b.intakes, id)
		b.wg.Done()
	}
	return err
}

// stopIntakes stops every intake's work this server runs.
func (b *backend) stopIntakes() {
	b.intakeMu.Lock()
	defer b.intakeMu.Unlock()
	for _, cancel := range b.intakes {
		cancel()
	}
}

// setIntakeStage records the stage an intake's agents are at, empty when
// they finished, and tells its followers with an event. The two are
// written together, so a status read that sees the stage finds its event.
func (b *backend) setIntakeStage(ctx context.Context, id int64, stage, failure string) error {
	body, err := json.Marshal(api.IntakeStageEvent{Stage: cmp.Or(stage, api.IntakeFinished), Error: failure})
	if err != nil {
		return fmt.Errorf("intake %d stage event: %w", id, err)
	}
	if _, err := b.st.MoveIntakeStage(ctx, id, stage, failure, string(body)); err != nil {
		return apiErr(err)
	}
	return nil
}

// agentEvent is an intake agent's event as recorded, named by its role,
// in the shape a run's agent events have.
type agentEvent struct {
	Agent string `json:"agent"`
	runtime.Event
}

// intakeRecorder records each of an intake's agents' events on the
// intake. A failed write is logged rather than ending the turn: the work
// matters more than its trace.
func (b *backend) intakeRecorder(ctx context.Context, id int64) func(role string, ev runtime.Event) {
	return func(role string, ev runtime.Event) {
		body, err := json.Marshal(agentEvent{Agent: role, Event: ev})
		if err == nil {
			_, err = b.st.AppendIntakeEvent(ctx, store.IntakeEvent{IntakeID: id, Kind: "agent_" + ev.Kind, Subject: role, Body: string(body)})
		}
		if err != nil {
			b.cfg.Log.Warn("record intake agent event", "intake", id, "kind", ev.Kind, "err", err)
		}
	}
}

// IntakeEvents lists an intake's own events after an ID, oldest first. An
// unknown intake wraps ErrNotFound.
func (b *backend) IntakeEvents(ctx context.Context, id, after int64) ([]api.Event, error) {
	if _, err := b.st.GetIntake(ctx, id); err != nil {
		return nil, apiErr(err)
	}
	evs, err := b.st.ListIntakeEvents(ctx, id, after)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	out := make([]api.Event, len(evs))
	for i, e := range evs {
		out[i] = api.Event{ID: e.ID, IntakeID: e.IntakeID, Kind: e.Kind, Subject: e.Subject, Body: e.Body, At: e.CreatedAt}
	}
	return out, nil
}

// workStage is the stage an intake's agents are at, or failed at, with
// when it began and the error; empty when they are not at work. A stage
// recorded as running that this server is not running was left by a
// server that stopped, so it failed. The stage is read again under
// intakeMu, so work that ended since d was read is not taken for that.
func (b *backend) workStage(ctx context.Context, d store.IntakeDoc) (string, *time.Time, string, error) {
	running := false
	if d.Stage != "" && d.Stage != api.IntakeFailed {
		b.intakeMu.Lock()
		defer b.intakeMu.Unlock()
		var err error
		if d, err = b.st.GetIntake(ctx, d.ID); err != nil {
			return "", nil, "", apiErr(err)
		}
		_, running = b.intakes[d.ID]
	}
	if d.Stage == "" {
		return "", nil, "", nil
	}
	at := d.StageAt
	if d.Stage == api.IntakeFailed || running {
		return d.Stage, &at, d.StageError, nil
	}
	return api.IntakeFailed, &at, fmt.Sprintf("afm serve stopped while the intake was %s; start it again", d.Stage), nil
}
