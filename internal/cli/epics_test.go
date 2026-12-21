package cli

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// The epic calls the UI makes; afm epic start uses StartEpic.

func (b *apiBackend) StartEpic(_ context.Context, r api.EpicRequest) (api.Epic, error) {
	e := api.Epic{EpicRow: api.EpicRow{Epic: r.Epic, Path: r.Path, Name: "shop", Latest: "1.0", Stage: api.EpicReviewing}}
	if r.Existing {
		e.Stage, e.Created, e.Existing, e.Uncarried = api.EpicReadyToBuild, 2, true, []string{"shop@v1.0#2.s1"}
	}
	return e, b.record("start epic %s path=%s existing=%t", r.Epic, r.Path, r.Existing)
}

func (b *apiBackend) Epics(context.Context) ([]api.EpicRow, error) {
	return nil, b.record("epics")
}

// epicSince is when the fake epic's architect began planning.
var epicSince = time.Date(2026, 12, 10, 13, 17, 0, 0, time.UTC)

func (b *apiBackend) Epic(_ context.Context, epic string) (api.Epic, error) {
	at := epicSince
	return api.Epic{EpicRow: api.EpicRow{Epic: epic, Stage: api.EpicPlanning}, Activity: api.Activity{
		Now:     api.ActivityLine{Who: api.WhoAFM, Agent: "architect", Text: "afm's architect is planning 12 tickets", Since: &at},
		Next:    api.ActivityLine{Who: api.WhoYou, Text: "you approve the plan here"},
		Problem: &api.ActivityProblem{Text: "afm could not read the PRD: no host", At: &at, Then: "afm reads it again at 14:17"},
		Feed:    []api.FeedStep{{Run: 7, Ticket: "DEV-40", Agent: "builder", Text: "Builder reported done", At: at}},
	}}, b.record("epic %s", epic)
}

// afm status --epic prints the epic's Now and Next lines as the API gives
// them, with the error afm hit and its latest steps.
func TestStatusOfAnEpicSaysNowAndNext(t *testing.T) {
	b := &apiBackend{}
	a, stdout, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"status", "--epic", "XY-4576"}); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if calls := sent(b.seen()); len(calls) != 1 || calls[0] != "epic XY-4576" {
		t.Fatalf("API calls = %q; want the epic's page", b.seen())
	}
	hm := epicSince.Local().Format("15:04")
	for _, w := range []string{
		"XY-4576: planning",
		"Now: afm's architect is planning 12 tickets, since " + hm,
		"Next: you approve the plan here",
		"Problem at " + hm + ": afm could not read the PRD: no host. afm reads it again at 14:17",
		"  " + hm + "  DEV-40  builder  Builder reported done",
	} {
		if !strings.Contains(stdout.String(), w) {
			t.Errorf("output does not contain %q:\n%s", w, stdout.String())
		}
	}
}

func (b *apiBackend) RefreshEpic(_ context.Context, epic string) (api.Epic, error) {
	return api.Epic{}, b.record("refresh epic %s", epic)
}

func (b *apiBackend) ApproveEpic(_ context.Context, epic, _ string) (api.EpicApproval, error) {
	return api.EpicApproval{}, b.record("approve epic %s", epic)
}

func (b *apiBackend) ApproveEpicChange(_ context.Context, epic string, id int64, _ string) (api.EpicApproval, error) {
	return api.EpicApproval{}, b.record("approve epic change %s %d", epic, id)
}

func (b *apiBackend) DismissEpicChange(_ context.Context, epic string, id int64, _, reason string) (api.EpicDismissal, error) {
	return api.EpicDismissal{Epic: epic, Dismissed: []int64{id}}, b.record("dismiss epic change %s %d reason=%s", epic, id, reason)
}

func (b *apiBackend) DismissEpicChanges(_ context.Context, epic, _, reason string) (api.EpicDismissal, error) {
	out := api.EpicDismissal{Epic: epic, Dismissed: []int64{4, 5}}
	if b.empty {
		out.Dismissed = nil
	}
	return out, b.record("dismiss epic changes %s reason=%s", epic, reason)
}

func (b *apiBackend) SetEpicSettings(_ context.Context, epic string, _ api.EpicSettings) (api.Epic, error) {
	return api.Epic{}, b.record("epic settings %s", epic)
}

func (b *apiBackend) RestartEpic(_ context.Context, epic, _ string) (api.Epic, error) {
	return api.Epic{}, b.record("restart epic %s", epic)
}

func (b *apiBackend) BuildEpic(_ context.Context, epic string, _ api.EpicBuildOptions) (api.Epic, error) {
	return api.Epic{}, b.record("build epic %s", epic)
}
