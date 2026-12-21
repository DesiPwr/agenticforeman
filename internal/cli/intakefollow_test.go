package cli

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

var reviewStart = time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)

// IntakeEvents is an earlier failed review's line, then a review that
// reports a line and a tool call, moves to drafting and finishes.
func (b *apiBackend) IntakeEvents(_ context.Context, id, after int64) ([]api.Event, error) {
	if err := b.record("intake events %d %d", id, after); err != nil {
		return nil, err
	}
	all := []api.Event{
		{ID: 1, IntakeID: id, Kind: "agent_text", Subject: "intake-review", Body: `{"agent":"intake-review","kind":"text","text":"an old try"}`, At: reviewStart.Add(-time.Hour)},
		{ID: 2, IntakeID: id, Kind: api.EventIntakeStage, Body: `{"stage":"reviewing"}`, At: reviewStart},
		{ID: 3, IntakeID: id, Kind: "agent_text", Subject: "intake-review", Body: `{"agent":"intake-review","kind":"text","text":"Reading the requirements"}`, At: reviewStart.Add(time.Second)},
		{ID: 4, IntakeID: id, Kind: "agent_tool_use", Subject: "intake-review", Body: `{"agent":"intake-review","kind":"tool_use","tool":"Grep"}`, At: reviewStart.Add(2 * time.Second)},
		{ID: 5, IntakeID: id, Kind: api.EventIntakeStage, Body: `{"stage":"drafting"}`, At: reviewStart.Add(time.Minute)},
		{ID: 6, IntakeID: id, Kind: api.EventIntakeStage, Body: b.intakeEnd(), At: reviewStart.Add(2 * time.Minute)},
	}
	var out []api.Event
	for _, e := range all {
		if e.ID > after {
			out = append(out, e)
		}
	}
	return out, nil
}

func (b *apiBackend) intakeEnd() string {
	if b.intake != nil && b.intake.Error != "" {
		return `{"stage":"failed","error":"` + b.intake.Error + `"}`
	}
	return `{"stage":"finished"}`
}

func reviewing() *api.IntakeStatus {
	at := reviewStart
	return &api.IntakeStatus{ID: 3, Name: "prd-billing", Version: "1.3", Epic: "DEV-10", Stage: api.IntakeReviewing, StartedAt: &at}
}

// afm intake draft returns once review has started, and says how to
// follow it.
func TestIntakeDraftSaysItStarted(t *testing.T) {
	b := &apiBackend{started: api.IntakeReviewing}
	a, stdout, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"intake", "draft", "3", "--repo", t.TempDir()}); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	for _, want := range []string{"Intake 3 is reviewing", "closing this terminal does not stop it", "afm intake status 3 --follow"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, stdout)
		}
	}
}

// afm intake status --follow prints the running stage's progress, not an
// earlier try's, until the work ends.
func TestIntakeStatusFollow(t *testing.T) {
	b := &apiBackend{intake: reviewing()}
	a, stdout, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"intake", "status", "3", "--follow"}); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	out := stdout.String()
	for _, want := range []string{"reviewing, since", "intake-review: Reading the requirements", "intake-review uses Grep",
		"Drafting started.", "Finished."} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "an old try") {
		t.Errorf("output shows an earlier try's line:\n%s", out)
	}
}

// A followed review that fails says why and exits as failed.
func TestIntakeStatusFollowFailure(t *testing.T) {
	st := reviewing()
	st.Error = "review: usage limit"
	b := &apiBackend{intake: st}
	a, stdout, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"intake", "status", "3", "--follow"}); code != exitFailed {
		t.Fatalf("exit %d, want failed: %s %s", code, stdout, stderr)
	}
	if !strings.Contains(stderr.String()+stdout.String(), "review: usage limit") {
		t.Errorf("output lacks the error:\n%s\n%s", stdout, stderr)
	}
}

func TestIntakeStatusTextAtWork(t *testing.T) {
	at := reviewStart
	for _, tt := range []struct {
		st   api.IntakeStatus
		want string
	}{
		{api.IntakeStatus{ID: 2, Stage: api.IntakeReviewing, StartedAt: &at}, "reviewing, since " + at.Local().Format(time.DateTime)},
		{api.IntakeStatus{ID: 2, Stage: api.IntakeDrafting, StartedAt: &at}, "afm intake status 2 --follow"},
		{api.IntakeStatus{ID: 2, Stage: api.IntakeFailed, StartedAt: &at, Error: "review: no login"},
			"failed: review: no login; start it again with afm intake draft 2 --repo <dir>"},
	} {
		if got := intakeStatusText(tt.st); !strings.Contains(got, tt.want) {
			t.Errorf("%s: %q lacks %q", tt.st.Stage, got, tt.want)
		}
	}
}
