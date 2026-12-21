package app

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// weekEnd is noon, so the page's local date is 29 Nov in most time zones.
var weekEnd = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

// twoRuns is a week of two runs. Run 5 merged DEV-40, stalled DEV-41 and
// held DEV-42 for a person; run 6 retried DEV-41 and merged it, stalled
// DEV-44 and left DEV-43's pull request open. They are given newest first,
// as the store lists runs.
func twoRuns() []weekRun {
	run5 := api.Report{
		Run:     api.Run{ID: 5, Epic: "Payments", State: store.RunFinished},
		Tickets: make([]api.Ticket, 3), States: map[string]int{"done": 1, "stalled": 1, "held": 1},
		Lines: []api.TicketLine{
			{Ticket: "DEV-40", State: scheduler.StateDone, PR: 20, TimeToPR: 90 * time.Minute, CIRounds: 1},
			{Ticket: "DEV-41", State: scheduler.StateStalled},
			{Ticket: "DEV-42", State: scheduler.StateHeld},
		},
		Held:       []api.HeldTicket{{Ticket: "DEV-42", Reason: "needs a product decision on refunds"}},
		Stalled:    []api.HeldTicket{{Ticket: "DEV-41", Reason: "tests kept failing"}},
		TotalUsage: api.Usage{CostUSD: 5.5},
		PlanStart:  &api.PlanReading{At: weekEnd.Add(-80 * time.Hour), Current: 0.1, Weekly: 0.2},
		PlanEnd:    &api.PlanReading{At: weekEnd.Add(-72 * time.Hour), Current: 0.45, Weekly: 0.6},
	}
	run6 := api.Report{
		Run:     api.Run{ID: 6, Epic: "Payments", State: store.RunStopped},
		Tickets: make([]api.Ticket, 3), States: map[string]int{"done": 1, "stalled": 1, "review": 1},
		Lines: []api.TicketLine{
			{Ticket: "DEV-41", State: scheduler.StateDone, PR: 22, TimeToPR: 30 * time.Minute, CIRounds: 2},
			{Ticket: "DEV-43", State: scheduler.StateReview, PR: 23, TimeToPR: 2 * time.Hour},
			{Ticket: "DEV-44", State: scheduler.StateStalled},
		},
		Held: []api.HeldTicket{},
		Stalled: []api.HeldTicket{{Ticket: "DEV-44", Reason: "no report twice", Ref: "refs/afm/recovery/DEV-44/9",
			Kept: "worktree /w/dev-44, recovery ref refs/afm/recovery/DEV-44/9"}},
		TotalUsage: api.Usage{CostUSD: 4},
		PlanStart:  &api.PlanReading{At: weekEnd.Add(-30 * time.Hour), Current: 0.05, Weekly: 0.62},
		PlanEnd:    &api.PlanReading{At: weekEnd.Add(-24 * time.Hour), Current: 0.3, Weekly: 0.8},
	}
	return []weekRun{{rep: run6, ended: weekEnd.Add(-24 * time.Hour)}, {rep: run5, ended: weekEnd.Add(-72 * time.Hour)}}
}

func TestWeekSumsUpEveryRun(t *testing.T) {
	t.Parallel()
	w := buildWeek(twoRuns(), weekEnd.Add(-week), weekEnd)
	if w.Merged != 2 || w.Held != 1 || w.Stalled != 1 {
		t.Errorf("merged %d, held %d, stalled %d; want 2, 1, 1 (DEV-41 merged on its retry)", w.Merged, w.Held, w.Stalled)
	}
	want := []api.WeekTicket{
		{Run: 5, State: scheduler.StateHeld, HeldTicket: api.HeldTicket{Ticket: "DEV-42", Reason: "needs a product decision on refunds"}},
		{Run: 6, State: scheduler.StateStalled, HeldTicket: api.HeldTicket{Ticket: "DEV-44", Reason: "no report twice",
			Ref: "refs/afm/recovery/DEV-44/9", Kept: "worktree /w/dev-44, recovery ref refs/afm/recovery/DEV-44/9"}},
	}
	if !slices.Equal(w.Open, want) {
		t.Errorf("Open\n got %+v\nwant %+v", w.Open, want)
	}
	if w.MedianTimeToPR != 90*time.Minute || w.CIRounds != 3 || w.CostUSD != 9.5 {
		t.Errorf("median %s, CI rounds %d, cost %.2f; want 1h30m, 3, 9.50", w.MedianTimeToPR, w.CIRounds, w.CostUSD)
	}
	if w.PlanStart == nil || w.PlanStart.Current != 0.1 || w.PlanEnd == nil || w.PlanEnd.Current != 0.3 {
		t.Errorf("PlanStart = %+v, PlanEnd = %+v; want run 5's start and run 6's end", w.PlanStart, w.PlanEnd)
	}
	if len(w.Runs) != 2 || w.Runs[0].Run.ID != 5 || w.Runs[1].Run.ID != 6 {
		t.Fatalf("Runs = %+v, want 5 then 6", w.Runs)
	}
	if r := w.Runs[0]; r.Tickets != 3 || r.Merged != 1 || r.CostUSD != 5.5 || !r.EndedAt.Equal(weekEnd.Add(-72*time.Hour)) {
		t.Errorf("run 5 = %+v", r)
	}
	if !w.From.Equal(weekEnd.Add(-week)) || !w.To.Equal(weekEnd) {
		t.Errorf("From %v To %v", w.From, w.To)
	}
}

// The tickets still open come first, then the runs, then the totals.
func TestWeekPagesPutTheOpenTicketsFirst(t *testing.T) {
	t.Parallel()
	w := buildWeek(twoRuns(), weekEnd.Add(-week), weekEnd)
	for name, page := range map[string]string{"text": w.Text, "markdown": w.Markdown} {
		order := []string{
			"Still open", "Held", "DEV-42", "run 5", "needs a product decision on refunds",
			"Stalled", "DEV-44", "run 6", "no report twice", "refs/afm/recovery/DEV-44/9",
			"Runs", "5", "Payments", "$5.50", "6",
			"Totals", "2 merged, 1 held, 1 stalled", "1h30m", "3 CI fix rounds", "$9.50",
			"10% at start", "30% at end", "weekly 20% to 80%",
		}
		at := 0
		for _, want := range order {
			i := strings.Index(page[at:], want)
			if i < 0 {
				t.Errorf("%s: %q missing after byte %d:\n%s", name, want, at, page)
				break
			}
			at += i + len(want)
		}
		if strings.Contains(page, "tests kept failing") {
			t.Errorf("%s lists DEV-41's stall, though its retry merged:\n%s", name, page)
		}
	}
	if !strings.HasPrefix(w.Markdown, "# Week to 29 Nov") || !strings.Contains(w.Markdown, "| Run |") {
		t.Errorf("markdown is not a page with a run table:\n%s", w.Markdown)
	}
}

func TestWeekWithNoRuns(t *testing.T) {
	t.Parallel()
	w := buildWeek(nil, weekEnd.Add(-week), weekEnd)
	if w.Merged+w.Held+w.Stalled+w.CIRounds != 0 || w.MedianTimeToPR != 0 || w.CostUSD != 0 || w.PlanStart != nil {
		t.Errorf("empty week = %+v", w)
	}
	for name, page := range map[string]string{"text": w.Text, "markdown": w.Markdown} {
		for _, want := range []string{"Nothing held or stalled.", "No runs ended this week.", "No pull requests opened.", "No plan usage reported."} {
			if !strings.Contains(page, want) {
				t.Errorf("%s lacks %q:\n%s", name, want, page)
			}
		}
	}
	body, err := json.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"runs":[]`, `"open":[]`} {
		if !strings.Contains(string(body), want) {
			t.Errorf("week JSON lacks %s:\n%s", want, body)
		}
	}
}

// The median of an even count is halfway between the middle two.
func TestWeekMedianOfAnEvenCount(t *testing.T) {
	t.Parallel()
	runs := []weekRun{{rep: api.Report{Run: api.Run{ID: 1}, Lines: []api.TicketLine{
		{Ticket: "A", TimeToPR: time.Hour}, {Ticket: "B"}, {Ticket: "C", TimeToPR: 2 * time.Hour},
	}}}}
	if got := buildWeek(runs, weekEnd.Add(-week), weekEnd).MedianTimeToPR; got != 90*time.Minute {
		t.Errorf("median = %s, want 1h30m (B opened no pull request)", got)
	}
}

func TestInWeek(t *testing.T) {
	t.Parallel()
	from := weekEnd.Add(-week)
	for _, tt := range []struct {
		name  string
		state string
		ended time.Time
		want  bool
	}{
		{"finished in the week", store.RunFinished, weekEnd.Add(-time.Hour), true},
		{"stopped in the week", store.RunStopped, weekEnd.Add(-6 * 24 * time.Hour), true},
		{"ended before it", store.RunFinished, from.Add(-time.Minute), false},
		{"ended right at its start", store.RunFinished, from, false},
		{"still running", store.RunRunning, weekEnd.Add(-time.Hour), false},
		{"never started", store.RunPlanned, weekEnd.Add(-time.Hour), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := inWeek(tt.state, tt.ended, from, weekEnd); got != tt.want {
				t.Errorf("inWeek = %v, want %v", got, tt.want)
			}
		})
	}
}

// The backend's week reads every run that ended in the last seven days, as
// the store keeps it, and leaves out a run still going.
func TestBackendWeekReportReadsTheWeeksRuns(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	seedMorning(t, f)
	f.b.cfg.Now = func() time.Time { return time.Now().Add(time.Hour) }

	w, err := f.b.WeekReport(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Runs) != 1 || w.Runs[0].Run.Epic != "Old" {
		t.Fatalf("Runs = %+v, want only the finished Old run", w.Runs)
	}

	if err := f.st.SetRunState(ctx, f.run.ID, store.RunFinished); err != nil {
		t.Fatal(err)
	}
	if w, err = f.b.WeekReport(ctx); err != nil {
		t.Fatal(err)
	}
	if len(w.Runs) != 2 || w.Runs[1].Run.ID != f.run.ID || w.Merged != 1 {
		t.Fatalf("Runs = %+v, merged %d; want both runs and DEV-30 merged", w.Runs, w.Merged)
	}
	var open []string
	for _, o := range w.Open {
		open = append(open, o.Ticket+" "+o.Reason)
	}
	if want := []string{"DEV-32 waits for a person to pick a vendor", "DEV-33 no report twice"}; !slices.Equal(open, want) {
		t.Errorf("Open = %q, want %q", open, want)
	}
	if !strings.HasPrefix(w.Text, "Week to ") || !strings.Contains(w.Markdown, "DEV-33") {
		t.Errorf("text:\n%s\nmarkdown:\n%s", w.Text, w.Markdown)
	}

	f.b.cfg.Now = func() time.Time { return time.Now().Add(8 * 24 * time.Hour) }
	if w, err = f.b.WeekReport(ctx); err != nil {
		t.Fatal(err)
	}
	if len(w.Runs) != 0 || len(w.Open) != 0 {
		t.Errorf("a week later: Runs = %+v, Open = %+v; want none", w.Runs, w.Open)
	}
}
