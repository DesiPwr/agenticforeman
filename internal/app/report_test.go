package app

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/checkoutput"
	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/resources"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

var reportStart = time.Date(2026, 11, 26, 22, 0, 0, 0, time.UTC)

// Kept is the scheduler's own sentence about where the work is (build.go's
// keep), which already names the recovery ref when one was made, so the
// page quotes it rather than calling it a worktree.
func TestWhereKeptQuotesTheSchedulersSentence(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		h    api.HeldTicket
		want string
	}{
		{"ref made", api.HeldTicket{Ref: "refs/afm/recovery/DEV-1/9", Kept: "worktree /w/dev-1, recovery ref refs/afm/recovery/DEV-1/9"},
			". Its work: worktree /w/dev-1, recovery ref refs/afm/recovery/DEV-1/9"},
		{"ref failed", api.HeldTicket{Kept: "worktree /w/dev-1 (recovery ref failed: disk full)"},
			". Its work: worktree /w/dev-1 (recovery ref failed: disk full)"},
		{"no worktree", api.HeldTicket{Kept: "no worktree was made"}, ". Its work: no worktree was made"},
		{"ref only", api.HeldTicket{Ref: "refs/afm/recovery/DEV-1/9"}, ". Its work: recovery ref refs/afm/recovery/DEV-1/9"},
		{"nothing", api.HeldTicket{}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := whereKept(tt.h); got != tt.want {
				t.Errorf("whereKept = %q, want %q", got, tt.want)
			}
		})
	}
}

func stallEv(t *testing.T, key, kind string, body map[string]any) store.Event {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return store.Event{Kind: kind, Subject: key, Body: string(b)}
}

// overnight is a run that went overnight: DEV-40 merged after a CI fix
// round and two reviews, DEV-41 stalled with its work in a recovery ref,
// DEV-42 is held by the plan for a person, DEV-43 waits to be merged, and a
// builder asked a question nobody has read.
func overnight(t *testing.T) reportInput {
	t.Helper()
	p := plan.Derive(nil, []plan.Ticket{{Key: "DEV-40"}, {Key: "DEV-41"}, {Key: "DEV-42"}, {Key: "DEV-43"}}, nil)
	p.Hold("DEV-42", "needs a product decision on refunds")
	return reportInput{
		run: store.Run{ID: 5, Epic: "Payments", State: "finished", Version: "v0.3.0", StartedBy: "n", StartedAt: reportStart},
		tickets: []store.Ticket{
			{Key: "DEV-40", State: scheduler.StateDone, PR: 20, StartedAt: reportStart, PROpenedAt: reportStart.Add(90 * time.Minute)},
			{Key: "DEV-41", State: scheduler.StateStalled, Branch: "afm/dev-41", StartedAt: reportStart},
			{Key: "DEV-42", State: scheduler.StateHeld},
			{Key: "DEV-43", State: scheduler.StateReview, PR: 21, StartedAt: reportStart.Add(time.Hour), PROpenedAt: reportStart.Add(3 * time.Hour)},
		},
		events: []store.Event{
			{Kind: scheduler.EventCIFixRound, Subject: "DEV-40", Body: `{"pr":20,"round":1}`},
			{Kind: scheduler.EventCIPassed, Subject: "DEV-40", Body: `{"pr":20}`},
			stallEv(t, "DEV-41", scheduler.EventStalled, map[string]any{
				"reason": "tests kept failing after 2 rounds", "ref": "refs/afm/recovery/DEV-41/1764", "kept": "worktree /w/dev-41, recovery ref refs/afm/recovery/DEV-41/1764"}),
			{Kind: scheduler.EventCIPassed, Subject: "DEV-43", Body: `{"pr":21}`},
		},
		plan: &p,
		questions: []api.Question{
			{ID: 1, From: "builder-DEV-41", To: operator, Body: "which currency table?", State: "open"},
			{ID: 2, From: "builder-DEV-40", To: operator, Body: "old question", State: "read"},
		},
		usage: sumUsage([]store.UsageTotal{
			{Ticket: "DEV-40", Role: "builder", Turns: 3, Tokens: store.Tokens{CostUSD: 2}},
			{Ticket: "DEV-40", Role: "reviewer", Turns: 2, Tokens: store.Tokens{CostUSD: 0.5}},
			{Ticket: "DEV-41", Role: "builder", Turns: 4, Tokens: store.Tokens{CostUSD: 3}},
		}),
		peaks: api.RunResources{RunID: 5, Samples: 2, Tickets: []api.TicketPeak{{Ticket: "DEV-40", Samples: 2, PeakMemory: 900 << 20}}},
		samples: []resources.Sample{
			{At: reportStart, Machine: resources.Machine{}},
			{At: reportStart.Add(time.Minute), Plan: &resources.PlanUsage{Current: 0.1, Weekly: 0.2}},
			{At: reportStart.Add(8 * time.Hour), Plan: &resources.PlanUsage{Current: 0.45, Weekly: 0.6}},
			{At: reportStart.Add(9 * time.Hour)},
		},
	}
}

// A ticket the run ended on while it waited is held saying what it waited for.
func TestReportHeldSaysWhatTheTicketWaitedFor(t *testing.T) {
	t.Parallel()
	h := held(store.Ticket{Key: "DEV-44", State: scheduler.StateHeld, Waits: "waits for a frozen contract on api"}, nil, nil)
	if h.Reason != "waits for a frozen contract on api" {
		t.Errorf("Reason = %q, want what it waited for", h.Reason)
	}
}

func TestReportPutsWhatNeedsAPersonFirst(t *testing.T) {
	t.Parallel()
	rep := buildReport(overnight(t), reportStart.Add(10*time.Hour))
	if want := []api.ReadyPR{{Ticket: "DEV-43", PR: 21, CI: "passed", OpenedAt: reportStart.Add(3 * time.Hour)}}; !slices.Equal(rep.Ready, want) {
		t.Errorf("Ready = %+v, want %+v", rep.Ready, want)
	}
	if want := []api.HeldTicket{{Ticket: "DEV-42", Reason: "needs a product decision on refunds"}}; !slices.Equal(rep.Held, want) {
		t.Errorf("Held = %+v, want %+v", rep.Held, want)
	}
	wantStalled := []api.HeldTicket{{Ticket: "DEV-41", Reason: "tests kept failing after 2 rounds",
		Ref: "refs/afm/recovery/DEV-41/1764", Kept: "worktree /w/dev-41, recovery ref refs/afm/recovery/DEV-41/1764"}}
	if !slices.Equal(rep.Stalled, wantStalled) {
		t.Errorf("Stalled = %+v, want %+v", rep.Stalled, wantStalled)
	}
	if len(rep.Questions) != 1 || rep.Questions[0].ID != 1 {
		t.Errorf("Questions = %+v, want only the open one", rep.Questions)
	}
}

func TestReportLinesAndPlanUsage(t *testing.T) {
	t.Parallel()
	rep := buildReport(overnight(t), reportStart.Add(10*time.Hour))
	want := []api.TicketLine{
		{Ticket: "DEV-40", State: "done", PR: 20, TimeToPR: 90 * time.Minute, ReviewRounds: 2, CIRounds: 1, CostUSD: 2.5, PeakMemory: 900 << 20},
		{Ticket: "DEV-41", State: "stalled", CostUSD: 3},
		{Ticket: "DEV-42", State: "held"},
		{Ticket: "DEV-43", State: "review", PR: 21, TimeToPR: 2 * time.Hour},
	}
	if !slices.Equal(rep.Lines, want) {
		t.Errorf("Lines\n got %+v\nwant %+v", rep.Lines, want)
	}
	if rep.PlanStart == nil || *rep.PlanStart != (api.PlanReading{At: reportStart.Add(time.Minute), Current: 0.1, Weekly: 0.2}) {
		t.Errorf("PlanStart = %+v", rep.PlanStart)
	}
	if rep.PlanEnd == nil || *rep.PlanEnd != (api.PlanReading{At: reportStart.Add(8 * time.Hour), Current: 0.45, Weekly: 0.6}) {
		t.Errorf("PlanEnd = %+v", rep.PlanEnd)
	}
}

// Text and Markdown say the same things in the same order: what needs a
// person, then the tickets, then the run's totals.
func TestReportPagesFollowTheMorningOrder(t *testing.T) {
	t.Parallel()
	rep := buildReport(overnight(t), reportStart.Add(10*time.Hour))
	for name, page := range map[string]string{"text": rep.Text, "markdown": rep.Markdown} {
		order := []string{
			"Needs you", "DEV-43", "#21", "afm merge DEV-43",
			"DEV-42", "needs a product decision on refunds",
			"DEV-41", "tests kept failing after 2 rounds", "refs/afm/recovery/DEV-41/1764",
			"builder-DEV-41", "which currency table?",
			"Tickets", "DEV-40", "1h30m", "$2.50", "900.0 MiB",
			"Totals", "4 tickets", "$5.50", "10% at start", "45% at end", "weekly 20% to 60%",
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
		if strings.Contains(page, "old question") {
			t.Errorf("%s shows a read question:\n%s", name, page)
		}
	}
	if !strings.HasPrefix(rep.Markdown, "# Run 5: Payments") || !strings.Contains(rep.Markdown, "| Ticket |") {
		t.Errorf("markdown is not a page with a ticket table:\n%s", rep.Markdown)
	}
}

// The report's detail says how long each ticket's checks waited on its
// builder's shell commands, the longest wait and its command.
func TestReportSaysHowLongChecksWaitedOnBuilderCommands(t *testing.T) {
	t.Parallel()
	wait := func(key, check, cmd string, ms int) store.Event {
		return store.Event{Kind: checkoutput.EventWaited, Subject: key,
			Body: fmt.Sprintf(`{"check":%q,"ticket":%q,"commands":[{"id":"x","command":%q}],"waited_ms":%d}`, check, key, cmd, ms)}
	}
	in := reportInput{run: store.Run{ID: 1, Epic: "E"}, usage: sumUsage(nil), peaks: api.RunResources{Tickets: []api.TicketPeak{}},
		events: []store.Event{
			wait("XY-4573", "stack_test", "gofmt -l . && git status", 651000),
			wait("XY-4573", "db setup", "go test ./...", 636000),
			wait("DEV-2", "make lint", "go vet ./...", 1200),
		}}
	text := buildReport(in, reportStart).Text
	for _, want := range []string{"Checks waiting on builder commands", "XY-4573  21m27s  2      10m51s (gofmt -l . && git status)", "DEV-2    1s"} {
		if !strings.Contains(text, want) {
			t.Errorf("report lacks %q:\n%s", want, text)
		}
	}
	if text := buildReport(reportInput{run: store.Run{ID: 1}, usage: sumUsage(nil)}, reportStart).Text; strings.Contains(text, "builder commands") {
		t.Errorf("a run with no waits shows a waits table:\n%s", text)
	}
}

func TestReportWithNothingForAPerson(t *testing.T) {
	t.Parallel()
	rep := buildReport(reportInput{run: store.Run{ID: 1, Epic: "E"}, usage: sumUsage(nil), peaks: api.RunResources{Tickets: []api.TicketPeak{}}}, reportStart)
	for name, page := range map[string]string{"text": rep.Text, "markdown": rep.Markdown} {
		for _, want := range []string{"Nothing needs you.", "No plan usage reported."} {
			if !strings.Contains(page, want) {
				t.Errorf("%s lacks %q:\n%s", name, want, page)
			}
		}
	}
	body, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"ready":[]`, `"held":[]`, `"stalled":[]`, `"questions":[]`, `"lines":[]`} {
		if !strings.Contains(string(body), want) {
			t.Errorf("report JSON lacks %s:\n%s", want, body)
		}
	}
}

// The backend's report reads the run from the store: its tickets, events,
// approved plan, questions, usage and samples.
func TestBackendReportIsTheMorningReport(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	seedMorning(t, f)
	rep, err := f.b.Report(context.Background(), api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Ready) != 2 || rep.Ready[0].Ticket != "DEV-28" || rep.Ready[1].Ticket != "DEV-31" {
		t.Errorf("Ready = %+v, want DEV-28 and DEV-31", rep.Ready)
	}
	if len(rep.Held) != 1 || rep.Held[0].Reason != "waits for a person to pick a vendor" {
		t.Errorf("Held = %+v", rep.Held)
	}
	if len(rep.Stalled) != 1 || rep.Stalled[0].Ref != "refs/afm/recovery/DEV-33/9" {
		t.Errorf("Stalled = %+v", rep.Stalled)
	}
	if len(rep.Questions) != 1 || rep.Questions[0].Body != "which db?" {
		t.Errorf("Questions = %+v", rep.Questions)
	}
	if len(rep.Lines) != 6 || rep.PlanStart == nil || rep.PlanStart.Current != 0.3 {
		t.Errorf("Lines = %+v, PlanStart = %+v", rep.Lines, rep.PlanStart)
	}
	if !strings.HasPrefix(rep.Text, "Run ") || !strings.Contains(rep.Markdown, "which db?") {
		t.Errorf("text:\n%s\nmarkdown:\n%s", rep.Text, rep.Markdown)
	}
}

// seedMorning gives the fixture's run an approved plan holding DEV-32, a
// stalled DEV-33 with a recovery ref, an open question and a plan reading.
func seedMorning(t *testing.T, f *backendFixture) {
	t.Helper()
	ctx := context.Background()
	p := plan.Derive(nil, []plan.Ticket{{Key: "DEV-28"}, {Key: "DEV-31"}, {Key: "DEV-32"}}, nil)
	p.Hold("DEV-32", "waits for a person to pick a vendor")
	body, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SavePlan(ctx, f.run.ID, string(body)); err != nil {
		t.Fatal(err)
	}
	if err := f.st.ApprovePlan(ctx, f.run.ID, "n"); err != nil {
		t.Fatal(err)
	}
	for _, tk := range []store.Ticket{
		{RunID: f.run.ID, Key: "DEV-32", State: scheduler.StateHeld},
		{RunID: f.run.ID, Key: "DEV-33", State: scheduler.StateStalled, Branch: "afm/dev-33"},
	} {
		if err := f.st.SaveTicket(ctx, tk); err != nil {
			t.Fatal(err)
		}
	}
	ev := stallEv(t, "DEV-33", scheduler.EventStalled, map[string]any{"reason": "no report twice", "ref": "refs/afm/recovery/DEV-33/9"})
	ev.RunID = f.run.ID
	if _, err := f.st.AppendEvent(ctx, ev); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.SendMessage(ctx, store.Message{RunID: f.run.ID, From: "builder-DEV-29", To: operator, Kind: store.KindQuestion, Body: "which db?"}); err != nil {
		t.Fatal(err)
	}
	appendSample(t, f.st, resources.Sample{RunID: f.run.ID, At: time.Unix(100, 0).UTC(), Plan: &resources.PlanUsage{Current: 0.3, Weekly: 0.4}})
}

// The report names each ticket by its approved plan's title, and says when
// the plan was approved and when the last ticket merged, for the board's
// plan to last merge.
func TestBackendReportHasTitlesAndPlanToMergeTimes(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	body, err := json.Marshal(plan.Derive(nil, []plan.Ticket{{Key: "DEV-28", Title: "Run board"}, {Key: "DEV-30", Title: "Inbox"}}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SavePlan(ctx, f.run.ID, string(body)); err != nil {
		t.Fatal(err)
	}
	if err := f.st.ApprovePlan(ctx, f.run.ID, "n"); err != nil {
		t.Fatal(err)
	}
	done, err := f.st.GetTicket(ctx, f.run.ID, "DEV-30")
	if err != nil {
		t.Fatal(err)
	}
	rep, err := f.b.Report(ctx, api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	titles := map[string]string{}
	for _, l := range rep.Lines {
		titles[l.Ticket] = l.Title
	}
	if titles["DEV-28"] != "Run board" || titles["DEV-30"] != "Inbox" || titles["DEV-29"] != "" {
		t.Errorf("titles = %v", titles)
	}
	if rep.PlanApproved == nil || rep.PlanApproved.IsZero() {
		t.Errorf("PlanApproved = %v, want the approval time", rep.PlanApproved)
	}
	if rep.LastMerged == nil || !rep.LastMerged.Equal(done.UpdatedAt) {
		t.Errorf("LastMerged = %v, want %v", rep.LastMerged, done.UpdatedAt)
	}
}

// With no approved plan and nothing merged, the report leaves both times out.
func TestReportWithoutPlanOrMergeLeavesTimesOut(t *testing.T) {
	t.Parallel()
	rep := buildReport(reportInput{run: store.Run{ID: 1}, tickets: []store.Ticket{{Key: "A", State: scheduler.StateReview}}}, reportStart)
	if rep.PlanApproved != nil || rep.LastMerged != nil {
		t.Errorf("PlanApproved = %v, LastMerged = %v, want both absent", rep.PlanApproved, rep.LastMerged)
	}
}

// A running run whose tickets left to build wait for a person's decision
// says so on the run board; one still building, or ended, does not.
func TestReportSaysTheRunWaitsForYourDecision(t *testing.T) {
	t.Parallel()
	waits := store.Ticket{Key: "DEV-138", State: scheduler.StateQueued, Waits: decision.Waits(store.PersonDecision{ID: 1, Question: "Add actor?"})}
	tests := []struct {
		name    string
		state   string
		tickets []store.Ticket
		want    string
	}{
		{name: "only the held ticket left", state: store.RunRunning,
			tickets: []store.Ticket{{Key: "DEV-137", State: scheduler.StateDone}, waits}, want: decision.WaitingForYou},
		{name: "another still building", state: store.RunRunning,
			tickets: []store.Ticket{{Key: "DEV-137", State: scheduler.StateBuilding}, waits}},
		{name: "run ended", state: store.RunFinished, tickets: []store.Ticket{waits}},
		{name: "nothing waits for a decision", state: store.RunRunning,
			tickets: []store.Ticket{{Key: "DEV-1", State: scheduler.StateQueued, Waits: "waits for a frozen contract on api"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rep := buildReport(reportInput{run: store.Run{ID: 49, State: tt.state}, tickets: tt.tickets}, reportStart)
			if rep.Waiting != tt.want {
				t.Errorf("Waiting = %q, want %q", rep.Waiting, tt.want)
			}
		})
	}
}
