package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/intake"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
)

// draftNow runs an intake draft to its end in the caller, as the
// background work IntakeDraft starts does, and returns what it made.
func draftNow(ctx context.Context, b *backend, id int64, r api.IntakeDraftRequest) (api.IntakeDraft, error) {
	jobCtx, job, out, err := b.beginIntake(ctx, id, r)
	if err != nil || out.Waiting {
		return out, err
	}
	return b.workIntake(jobCtx, job)
}

// heldAgents are intake agents that report a line, then wait to be let go
// before writing, so a test can look at an intake while its agent runs.
type heldAgents struct {
	intakeAgents
	started chan string
	release chan error
}

func (h *heldAgents) Start(ctx context.Context, req runtime.Request) (runtime.Result, error) {
	if req.OnEvent != nil {
		req.OnEvent(runtime.Event{Kind: runtime.EventText, Text: "reading the requirements"})
		req.OnEvent(runtime.Event{Kind: runtime.EventToolUse, Tool: "Grep"})
	}
	h.started <- req.Agent.Role
	select {
	case err := <-h.release:
		if err != nil {
			return runtime.Result{}, err
		}
	case <-ctx.Done():
		return runtime.Result{}, fmt.Errorf("held agent: %w", ctx.Err())
	}
	return h.intakeAgents.Start(ctx, req)
}

func heldBackend(t *testing.T) (*backend, int64, *heldAgents) {
	t.Helper()
	agents := &heldAgents{intakeAgents: intakeAgents{writes: draftWrites(totalsClause)}, started: make(chan string, 4), release: make(chan error)}
	b, id := draftBackend(t, &agents.intakeAgents, pack.Pack{})
	b.cfg.IntakeRuntime = func(pack.Pack) (intake.Runner, error) { return agents, nil }
	t.Cleanup(b.Close)
	return b, id, agents
}

// awaitStage waits for the intake's status to reach stage.
func awaitStage(t *testing.T, b *backend, id int64, stage string) api.IntakeStatus {
	t.Helper()
	var st api.IntakeStatus
	var err error
	if !eventually(func() bool {
		st, err = b.IntakeStatus(context.Background(), id)
		return err != nil || st.Stage == stage
	}) {
		t.Fatalf("stage = %q, error %q; want %q", st.Stage, st.Error, stage)
	}
	if err != nil {
		t.Fatalf("IntakeStatus: %v", err)
	}
	return st
}

// IntakeDraft returns once review has started; while it runs the status
// says reviewing and since when, then drafting, and the agents' progress
// is recorded on the intake.
func TestIntakeStatusWhileReviewRuns(t *testing.T) {
	t.Parallel()
	b, id, agents := heldBackend(t)
	ctx := context.Background()
	d, err := b.IntakeDraft(ctx, id, api.IntakeDraftRequest{Repo: t.TempDir()})
	if err != nil || d.Started != api.IntakeReviewing {
		t.Fatalf("IntakeDraft = %+v, %v; want review started", d, err)
	}
	<-agents.started
	st := awaitStage(t, b, id, api.IntakeReviewing)
	if st.StartedAt == nil || st.StartedAt.IsZero() {
		t.Errorf("reviewing with no start time: %+v", st)
	}
	docs, err := b.IntakeDocs(ctx)
	if err != nil || len(docs) != 1 || docs[0].Stage != api.IntakeReviewing || docs[0].StartedAt == nil {
		t.Errorf("IntakeDocs = %+v, %v; want the intake shown reviewing", docs, err)
	}
	if _, err := b.IntakeDraft(ctx, id, api.IntakeDraftRequest{Repo: t.TempDir()}); !errors.Is(err, api.ErrConflict) {
		t.Errorf("a second start while reviewing: %v, want ErrConflict", err)
	}
	agents.release <- nil
	<-agents.started
	awaitStage(t, b, id, api.IntakeDrafting)
	agents.release <- nil
	awaitStage(t, b, id, api.IntakeDrafted)

	evs, err := b.IntakeEvents(ctx, id, 0)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, e := range evs {
		if e.IntakeID != id {
			t.Errorf("event %+v is not intake %d's", e, id)
		}
		kinds = append(kinds, e.Kind+" "+e.Subject+" "+e.Body)
	}
	got := strings.Join(kinds, "\n")
	for _, want := range []string{`intake_stage  {"stage":"reviewing"}`, `agent_text intake-review`, `reading the requirements`,
		`agent_tool_use intake-review`, `"tool":"Grep"`, `intake_stage  {"stage":"drafting"}`, `agent_text intake-draft`,
		`intake_stage  {"stage":"finished"}`} {
		if !strings.Contains(got, want) {
			t.Errorf("events:\n%s\nwant %s", got, want)
		}
	}
}

// A review that fails is recorded as failed with its error, and starting
// it again runs review again.
func TestFailedReviewIsRecordedAndRestartable(t *testing.T) {
	t.Parallel()
	b, id, agents := heldBackend(t)
	ctx := context.Background()
	if _, err := b.IntakeDraft(ctx, id, api.IntakeDraftRequest{Repo: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	<-agents.started
	agents.release <- errors.New("you have hit your usage limit")
	st := awaitStage(t, b, id, api.IntakeFailed)
	if !strings.Contains(st.Error, "usage limit") || st.StartedAt == nil {
		t.Errorf("failed status = %+v, want the error and when", st)
	}
	evs, _ := b.IntakeEvents(ctx, id, 0)
	if last := evs[len(evs)-1]; last.Kind != api.EventIntakeStage || !strings.Contains(last.Body, `"stage":"failed"`) || !strings.Contains(last.Body, "usage limit") {
		t.Errorf("last event = %+v, want the failure", last)
	}

	d, err := b.IntakeDraft(ctx, id, api.IntakeDraftRequest{Repo: t.TempDir()})
	if err != nil || d.Started != api.IntakeReviewing {
		t.Fatalf("starting again = %+v, %v; want review started", d, err)
	}
	if role := <-agents.started; role != intake.RoleReview {
		t.Errorf("restart ran %s, want review again", role)
	}
	if st := awaitStage(t, b, id, api.IntakeReviewing); st.Error != "" {
		t.Errorf("restarted status keeps the old error: %+v", st)
	}
	agents.release <- nil
	<-agents.started
	agents.release <- nil
	awaitStage(t, b, id, api.IntakeDrafted)
}

// A stage recorded as running that no job of this server runs was left
// by a server that stopped: it shows as failed, and can start again.
func TestStageLeftByAStoppedServerShowsFailed(t *testing.T) {
	t.Parallel()
	agents := &intakeAgents{writes: draftWrites(totalsClause)}
	b, id := draftBackend(t, agents, pack.Pack{})
	ctx := context.Background()
	if err := b.st.SetIntakeStage(ctx, id, api.IntakeReviewing, ""); err != nil {
		t.Fatal(err)
	}
	st, err := b.IntakeStatus(ctx, id)
	if err != nil || st.Stage != api.IntakeFailed || !strings.Contains(st.Error, "stopped") {
		t.Errorf("status = %+v, %v; want failed, saying the server stopped", st, err)
	}
	if _, err := draftNow(ctx, b, id, api.IntakeDraftRequest{Repo: t.TempDir()}); err != nil {
		t.Errorf("starting again: %v", err)
	}
}
