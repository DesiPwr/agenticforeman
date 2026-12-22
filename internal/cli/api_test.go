package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/disk"
	"github.com/DesiPwr/agenticforeman/internal/github"
)

const cliToken = "cli-test-token"

// apiBackend stands behind a real API server in these tests, so a command
// that passes has made a real call over HTTP with the token.
type apiBackend struct {
	mu    sync.Mutex
	calls []string
	err   error
	start api.RunOptions
	plan  api.PlanOptions
	gc    api.GCOptions
	empty bool
	// created is the project the last project add kept.
	created api.Project
	// localOnly are the kept project's local-only checks.
	localOnly []string
	// testCommands are the kept project's named one-test commands.
	testCommands map[string]string
	// ended, when set, is the body of the run's end event. A run with none
	// ends once it is stopped.
	ended   string
	stopped bool
	// later, when set, is the body of the end event of the run continued
	// after it ended.
	later string
	// following, when set, has a start find its run already started.
	following bool
	// usage is the plan's usage on the resources sample.
	usage *api.PlanUsage
	// planOnly, when set, is a run with no sample yet: plan usage alone.
	planOnly *api.PlanUsage
	// github is the server's GitHub calls, sent with planOnly.
	github *github.Usage
	// intake, when set, is the status IntakeStatus answers, and started
	// the stage IntakeDraft says it started.
	intake  *api.IntakeStatus
	started string
	// addedState is the state of the run tickets are added to.
	addedState string
	// continued is what the last continue was told to change.
	continued api.ContinueOptions
	// set is the last settings a PUT kept.
	set api.Settings
}

func (b *apiBackend) AddRunTickets(_ context.Context, r api.RunRef, o api.AddTicketsOptions) (api.Run, error) {
	first := ""
	if o.First {
		first = " first"
	}
	return api.Run{ID: int64(r), Epic: "P", State: b.addedState}, b.record("add %v to %s by %s%s", o.Tickets, r, o.By, first)
}

func (b *apiBackend) MarkFirst(_ context.Context, r api.RunRef, o api.FirstOptions) (api.FirstResult, error) {
	res := api.FirstResult{RunID: 7, First: []string{"DEV-1", "DEV-2"}}
	if o.Clear {
		res.First = nil
	}
	return res, b.record("first %s %v %s clear=%v", r, o.Tickets, o.By, o.Clear)
}

func (b *apiBackend) Plan(_ context.Context, o api.PlanOptions) (api.PlanResult, error) {
	b.plan = o
	return api.PlanResult{Text: "Plan for run 1\n"}, b.record("plan %s %s", o.Mode, o.Project)
}

func (b *apiBackend) TicketTracker(_ context.Context, r api.RunRef, key string) (api.TrackerTicket, error) {
	return api.TrackerTicket{Key: key}, b.record("tracker %s %s", r, key)
}

func (b *apiBackend) TicketTimeline(_ context.Context, r api.RunRef, key string) ([]api.TimelineStep, error) {
	return nil, b.record("timeline %s %s", r, key)
}

func (b *apiBackend) RunPlan(_ context.Context, r api.RunRef) (api.PlanView, error) {
	return api.PlanView{}, b.record("plan of %s", r)
}

func (b *apiBackend) Decisions(_ context.Context, r api.RunRef) ([]api.PlanDecision, error) {
	return nil, b.record("decisions of %s", r)
}

func (b *apiBackend) ApprovePlan(_ context.Context, r api.RunRef, by string) (api.PlanView, error) {
	return api.PlanView{}, b.record("approve plan of %s by %s", r, by)
}

func (b *apiBackend) ApprovePlanSplit(_ context.Context, r api.RunRef, by, split string) (api.PlanView, error) {
	return api.PlanView{}, b.record("approve plan of %s by %s %s split", r, by, split)
}

func (b *apiBackend) RejectPlan(_ context.Context, r api.RunRef, by, reason string) (api.PlanView, error) {
	return api.PlanView{}, b.record("reject plan of %s by %s: %s", r, by, reason)
}

func (b *apiBackend) DismissPlan(_ context.Context, r api.RunRef, by, reason string) (api.PlanView, error) {
	return api.PlanView{}, b.record("dismiss plan of %s by %s: %s", r, by, reason)
}

func (b *apiBackend) MovePlanTicket(_ context.Context, r api.RunRef, ticket, repo, by string) (api.PlanView, error) {
	return api.PlanView{}, b.record("move %s of %s to %s by %s", ticket, r, repo, by)
}

func (b *apiBackend) TryStack(_ context.Context, o api.TryOptions, _ func(api.TryStep)) (api.TryResult, error) {
	return api.TryResult{Passed: true}, b.record("try %s", o.Options.Repo)
}

func (b *apiBackend) record(format string, args ...any) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, fmt.Sprintf(format, args...))
	return b.err
}

// seen is a copy of the calls so far. A test reads them through it: a
// followed run's event stream can still be recording on the server after
// the command returns.
func (b *apiBackend) seen() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.calls)
}

// WithRecipe stands in for the server's defaults: a run sent with no checks
// gets the ones a repo whose Makefile has both targets would.
func (b *apiBackend) WithRecipe(_ context.Context, o api.RunOptions) (api.RunOptions, error) {
	if len(o.Checks) == 0 {
		o.Checks = []string{"make lint", "make test"}
	}
	return o, nil
}

func (b *apiBackend) StartRun(_ context.Context, o api.RunOptions) (api.Run, error) {
	b.start = o
	return api.Run{ID: 7, Epic: o.Project, Following: b.following}, b.record("start %s", o.Project)
}

// ContinueRun continues a run whose earlier stop is its event 2, which the
// continued run is followed after.
func (b *apiBackend) ContinueRun(_ context.Context, r api.RunRef, o api.ContinueOptions) (api.Run, error) {
	b.mu.Lock()
	b.continued = o
	b.mu.Unlock()
	return api.Run{ID: int64(r), Epic: "P", State: "running", FromEvent: 2}, b.record("continue %s", r)
}

func (b *apiBackend) Runs(context.Context) ([]api.RunSummary, error) {
	return nil, b.record("runs")
}

func (b *apiBackend) RunStatus(_ context.Context, r api.RunRef) (api.Status, error) {
	return api.Status{Text: "Run 7 table\n"}, b.record("status %s", r)
}

func (b *apiBackend) StopRun(_ context.Context, r api.RunRef) (api.Run, error) {
	b.mu.Lock()
	b.stopped = true
	b.mu.Unlock()
	return api.Run{ID: 7, State: "stopping"}, b.record("stop %s", r)
}

func (b *apiBackend) Tickets(_ context.Context, r api.RunRef) ([]api.Ticket, error) {
	if b.empty {
		return nil, b.record("tickets %s", r)
	}
	return []api.Ticket{{Key: "DEV-1", State: "review", PR: 4}}, b.record("tickets %s", r)
}

func (b *apiBackend) Ticket(_ context.Context, r api.RunRef, key string) (api.Ticket, error) {
	return api.Ticket{Key: key}, b.record("ticket %s %s", r, key)
}

func (b *apiBackend) Questions(_ context.Context, r api.RunRef) ([]api.Question, error) {
	if b.empty {
		return nil, b.record("questions %s", r)
	}
	return []api.Question{{ID: 2, From: "builder-1", To: "operator", Body: "which db?", State: "open"}}, b.record("questions %s", r)
}

func (b *apiBackend) Inbox(_ context.Context, r api.RunRef) ([]api.InboxItem, error) {
	if b.empty {
		return nil, b.record("inbox %s", r)
	}
	return []api.InboxItem{{Kind: "merge", Subject: "DEV-1", Text: "pull request #4 is open"}}, b.record("inbox %s", r)
}

func (b *apiBackend) RequestApproval(_ context.Context, r api.RunRef, key, reviewer string) error {
	return b.record("approval %s %s %s", r, key, reviewer)
}

func (b *apiBackend) Merge(_ context.Context, r api.RunRef, key string, o api.MergeOptions) (api.MergeResult, error) {
	return api.MergeResult{Ticket: key, RunID: 7, PR: 4, Commit: "abc", URL: "https://github.com/o/r/pull/4"},
		b.record("merge %s %s %s %s %s", r, key, o.GitHubRepo, o.Method, o.By)
}

func (b *apiBackend) Resume(_ context.Context, r api.RunRef, key string, o api.ResumeOptions) (api.ResumeResult, error) {
	return api.ResumeResult{Ticket: key, RunID: 7, By: o.By, Note: o.Note, Session: "sess-1", Status: "Todo"},
		b.record("resume %s %s %s %s %v", r, key, o.By, o.Note, o.Confirm)
}

func (b *apiBackend) Rework(_ context.Context, r api.RunRef, key string, o api.ReworkOptions) (api.ReworkResult, error) {
	return api.ReworkResult{Ticket: key, RunID: 7, PR: 4, By: o.By, Note: o.Note, Round: 1, Rounds: 2},
		b.record("rework %s %s %s %s", r, key, o.By, o.Note)
}

func (b *apiBackend) DropTicket(_ context.Context, r api.RunRef, key string, o api.DropOptions) (api.DropResult, error) {
	res := api.DropResult{Ticket: key, RunID: 7, By: o.By, Reason: o.Reason, Was: "held"}
	if key == "DEV-2" {
		res.PR = 9
	}
	return res, b.record("drop %s %s %s %s", r, key, o.By, o.Reason)
}

func (b *apiBackend) ReleaseRepair(_ context.Context, repo string, o api.RepairReleaseOptions) (api.RepairReleaseResult, error) {
	return api.RepairReleaseResult{Repo: repo, Base: "main", Fix: "BILL-1", By: o.By, Reason: o.Reason},
		b.record("repair release %s %s %s", repo, o.By, o.Reason)
}

func (b *apiBackend) HoldTicket(_ context.Context, r api.RunRef, key string, o api.HoldOptions) (api.HoldResult, error) {
	return api.HoldResult{Ticket: key, RunID: 7, By: o.By, Reason: o.Reason, Was: "building"},
		b.record("hold %s %s %s %s", r, key, o.By, o.Reason)
}

func (b *apiBackend) ResolveRun(_ context.Context, r api.RunRef) (api.RunRef, error) {
	if r == api.Latest {
		return 7, nil
	}
	return r, nil
}

func (b *apiBackend) Say(_ context.Context, r api.RunRef, agent string, o api.SayOptions) (api.Message, error) {
	return api.Message{ID: 3, To: agent, Body: o.Body}, b.record("say %s %s %s %v", r, agent, o.Body, o.Queue)
}

func (b *apiBackend) Reply(_ context.Context, r api.RunRef, id int64, o api.SayOptions) (api.Message, error) {
	return api.Message{ID: 40, To: "builder-DEV-383", Body: o.Body}, b.record("reply %s %d %s", r, id, o.Body)
}

func (b *apiBackend) Events(_ context.Context, r api.RunRef, after int64) ([]api.Event, error) {
	if err := b.record("events %s %d", r, after); err != nil {
		return nil, err
	}
	var evs []api.Event
	if after < 1 {
		evs = append(evs, api.Event{ID: 1, Kind: "ticket_state", Subject: "DEV-1", Body: "building", At: time.Date(2026, 11, 26, 9, 30, 0, 0, time.UTC)})
	}
	b.mu.Lock()
	ended := b.ended
	if ended == "" && b.stopped {
		ended = "stopped: context canceled"
	}
	b.mu.Unlock()
	if ended != "" && after < 2 {
		evs = append(evs, api.Event{ID: 2, Kind: api.EventRunEnded, Subject: "run", Body: ended})
	}
	if b.later != "" && after < 3 {
		evs = append(evs, api.Event{ID: 3, Kind: api.EventRunEnded, Subject: "run", Body: b.later})
	}
	return evs, nil
}

func (b *apiBackend) Report(_ context.Context, r api.RunRef) (api.Report, error) {
	return api.Report{Text: "Run 7 report\n", Markdown: "# Run 7: Epic\n"}, b.record("report %s", r)
}

func (b *apiBackend) WeekReport(context.Context) (api.WeekReport, error) {
	return api.WeekReport{Text: "Week to 29 Nov\n", Markdown: "# Week to 29 Nov\n"}, b.record("week report")
}

func (b *apiBackend) EpicPerformance(_ context.Context, epic string) (api.EpicPerformance, error) {
	return api.EpicPerformance{Epic: epic, Text: "Epic " + epic + ": performance\n", Markdown: "# Epic " + epic + ": performance\n"},
		b.record("epic performance %s", epic)
}

func (b *apiBackend) GC(_ context.Context, o api.GCOptions) (api.GCResult, error) {
	b.gc = o
	if b.empty {
		return api.GCResult{DryRun: o.DryRun}, b.record("gc %v", o.DryRun)
	}
	return api.GCResult{DryRun: o.DryRun, Removed: []string{"DEV-2"}}, b.record("gc %v", o.DryRun)
}

// Resources answers with a sample the server has already sorted, heaviest
// first, as the backend does.
func (b *apiBackend) Resources(_ context.Context, r api.RunRef) (api.Sample, error) {
	if b.empty {
		return api.Sample{}, errors.Join(b.record("resources %s", r), fmt.Errorf("run 7 has no resource sample yet: %w", api.ErrNotFound))
	}
	if b.planOnly != nil {
		return api.Sample{RunID: 7, Plan: b.planOnly, GitHub: b.github}, b.record("resources %s", r)
	}
	return api.Sample{
		RunID: 7, At: time.Date(2026, 11, 26, 9, 30, 0, 0, time.UTC),
		Machine: api.Machine{CPUs: 8, MemoryTotalBytes: 16 << 30, Usage: api.ResourceUsage{CPUPercent: 91, MemoryBytes: 3 << 30},
			Disk: &disk.Space{HostFree: 120 * disk.GB, DockerFree: 38 * disk.GB, Docker: true}},
		Plan: b.usage,
		Tickets: []api.TicketUsage{
			{Ticket: "DEV-2", Project: "afm7-dev-2", Stack: api.ResourceUsage{CPUPercent: 40, MemoryBytes: 1 << 30},
				Usage: api.ResourceUsage{CPUPercent: 40, MemoryBytes: 1 << 30}},
			{Ticket: "DEV-1", Agents: api.ResourceUsage{CPUPercent: 85, MemoryBytes: 450 << 20},
				Usage: api.ResourceUsage{CPUPercent: 85, MemoryBytes: 450 << 20}},
		},
		Agents: []api.AgentUsage{
			{Agent: "reviewer", Role: "reviewer", Ticket: "DEV-1", PGID: 200, Usage: api.ResourceUsage{CPUPercent: 10, MemoryBytes: 300 << 20}},
			{Agent: "builder-DEV-1", Role: "builder", Ticket: "DEV-1", PGID: 100, Usage: api.ResourceUsage{CPUPercent: 75, MemoryBytes: 150 << 20}},
		},
	}, b.record("resources %s", r)
}

func (b *apiBackend) RunResources(_ context.Context, r api.RunRef) (api.RunResources, error) {
	return api.RunResources{RunID: 7}, b.record("run resources %s", r)
}

func TestTopShowsTheHeaviestFirst(t *testing.T) {
	b := &apiBackend{}
	a, stdout, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"top", "--run", "7"}); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if len(b.seen()) != 1 || b.seen()[0] != "resources 7" {
		t.Fatalf("API calls = %q, want one resources call", b.seen())
	}
	out := stdout.String()
	for _, want := range []string{"8 CPUs", "91% CPU", "3.0 GiB of 16.0 GiB", "afm7-dev-2", "1.0 GiB", "450.0 MiB", "pgid 200",
		"Disk: 120 GB free on the host, 38 GB free in Docker"} {
		if !strings.Contains(out, want) {
			t.Errorf("output does not contain %q:\n%s", want, out)
		}
	}
	order := []string{"DEV-2", "DEV-1  ", "reviewer", "builder-DEV-1"}
	last := -1
	for _, w := range order {
		i := strings.Index(out[last+1:], w)
		if i < 0 {
			t.Fatalf("%q missing or out of order (want %v):\n%s", w, order, out)
		}
		last += 1 + i
	}
}

// Plan usage shows above the processes, each window with the model it
// covers and the time left until it resets. A window with no figure says so
// rather than showing 0%.
func TestTopShowsPlanUsageAboveTheProcesses(t *testing.T) {
	now := time.Date(2026, 11, 26, 9, 30, 0, 0, time.UTC)
	used := func(f float64) *float64 { return &f }
	for _, tt := range []struct {
		name  string
		usage *api.PlanUsage
		want  []string
	}{
		{"two windows", &api.PlanUsage{Current: 0.69, Weekly: 0.69, Windows: []api.PlanWindow{
			{Name: "seven_day", Model: "all models", Used: used(0.69), ResetsAt: now.Add(50*time.Hour + 5*time.Minute)},
			{Name: "seven_day_fable", Model: "Fable", Used: used(0.4), ResetsAt: now.Add(2*time.Hour + 30*time.Minute)},
		}}, []string{"PLAN", "MODEL", "USED", "RESETS", "seven_day", "all models", "69%", "in 2d 2h", "seven_day_fable", "Fable", "40%",
			"in 2h 30m", "TICKET"}},
		{"none", nil, []string{"Plan usage: no figure yet", "TICKET"}},
		{"one with no figure", &api.PlanUsage{Windows: []api.PlanWindow{
			{Name: "five_hour", Model: "all models", ResetsAt: now.Add(-10 * time.Minute)},
		}}, []string{"five_hour", "no figure", "reset 10m ago", "TICKET"}},
		// Before the first turn, the /usage probe gives the week's figure but
		// no windows.
		{"probe only", &api.PlanUsage{Current: 0.69, Weekly: 0.69, Windows: []api.PlanWindow{}},
			[]string{"Plan usage: 69% of the week", "no window figures yet", "TICKET"}},
		// The server's own read says how old it is, and why a newer one failed.
		{"the server's read", &api.PlanUsage{Current: 0.38, Weekly: 0.38, Windows: []api.PlanWindow{}, At: now.Add(-4 * time.Minute),
			Failed: "claude -p /usage: exit status 1"},
			[]string{"Plan usage: 38% of the week, read 4m ago", "the latest read failed: claude -p /usage: exit status 1", "TICKET"}},
		{"being read", &api.PlanUsage{Windows: []api.PlanWindow{}, Reading: true},
			[]string{"Plan usage: being read", "TICKET"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a, stdout, stderr := apiApp(t, &apiBackend{usage: tt.usage})
			a.Now = func() time.Time { return now }
			if code := a.Run(context.Background(), []string{"top"}); code != exitOK {
				t.Fatalf("exit %d, stderr %q", code, stderr.String())
			}
			out := stdout.String()
			last := -1
			for _, w := range tt.want {
				i := strings.Index(out[last+1:], w)
				if i < 0 {
					t.Fatalf("%q missing or out of order (want %v):\n%s", w, tt.want, out)
				}
				last += 1 + i
			}
			if plan := out[:strings.Index(out, "TICKET")]; strings.Contains(plan, " 0%") {
				t.Errorf("plan usage shows 0%%:\n%s", out)
			}
		})
	}
}

// A server answers a run with no sample yet with plan usage alone.
func TestTopWithPlanUsageAloneSaysThereIsNoSample(t *testing.T) {
	now := time.Date(2026, 12, 2, 9, 30, 0, 0, time.UTC)
	b := &apiBackend{planOnly: &api.PlanUsage{Weekly: 0.38, Windows: []api.PlanWindow{}, At: now.Add(-time.Minute)}}
	a, stdout, stderr := apiApp(t, b)
	a.Now = func() time.Time { return now }
	if code := a.Run(context.Background(), []string{"top"}); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	out := stdout.String()
	if !strings.Contains(out, "Plan usage: 38% of the week, read 1m ago") || !strings.Contains(out, "No resource sample yet") ||
		strings.Contains(out, "TICKET") {
		t.Errorf("output:\n%s\nwant plan usage and no sample", out)
	}
}

// afm top shows the server's GitHub calls in the last hour and the REST
// allowance left, and says when it is low.
func TestTopShowsGitHubCallsAndAllowance(t *testing.T) {
	now := time.Date(2026, 12, 5, 19, 30, 0, 0, time.UTC)
	for _, tt := range []struct {
		name  string
		usage github.Usage
		want  []string
	}{
		{"plenty left", github.Usage{REST: 640, NotModified: 120, Cached: 900, GraphQL: 35, Limit: 5000, Remaining: 4200,
			Reset: now.Add(47 * time.Minute)},
			[]string{"GitHub in the last hour: 640 REST calls (120 more answered 304 Not Modified, 900 answered from afm's cache), 35 GraphQL.",
				"GitHub allowance: 4200 of 5000 REST calls left, resets in 47m"}},
		{"low", github.Usage{REST: 4600, Limit: 5000, Remaining: 400, Reset: now.Add(47 * time.Minute), Low: true},
			[]string{"400 of 5000 REST calls left", "Low: afm polls slowly until then."}},
		{"not reported", github.Usage{}, []string{"GitHub allowance: not reported yet."}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b := &apiBackend{planOnly: &api.PlanUsage{Weekly: 0.38, Windows: []api.PlanWindow{}, At: now}, github: &tt.usage}
			a, stdout, stderr := apiApp(t, b)
			a.Now = func() time.Time { return now }
			if code := a.Run(context.Background(), []string{"top"}); code != exitOK {
				t.Fatalf("exit %d, stderr %q", code, stderr.String())
			}
			for _, w := range tt.want {
				if !strings.Contains(stdout.String(), w) {
					t.Errorf("output does not contain %q:\n%s", w, stdout.String())
				}
			}
		})
	}
}

func TestTopWithNoSampleFails(t *testing.T) {
	a, _, stderr := apiApp(t, &apiBackend{empty: true})
	if code := a.Run(context.Background(), []string{"top"}); code != exitFailed {
		t.Fatalf("exit %d, want %d", code, exitFailed)
	}
	if !strings.Contains(stderr.String(), "no resource sample yet") {
		t.Errorf("stderr %q does not say why", stderr.String())
	}
}

// apiApp is an App whose API calls reach a real server in front of b.
func apiApp(t *testing.T, b api.Backend) (App, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	s, err := api.NewServer(b, api.ServerConfig{Token: cliToken, Poll: 5 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	var stdout, stderr bytes.Buffer
	a := App{Version: "v9", Stdout: &stdout, Stderr: &stderr,
		Connect: func(string) (*api.Client, error) { return api.NewClient(ts.URL, cliToken, nil) }}
	return a, &stdout, &stderr
}

func TestEveryAPICommandIsAnAPICall(t *testing.T) {
	tests := []struct {
		args     []string
		wantCall string
		wantOut  string
	}{
		{[]string{"start", "--project", "Epic", "--team", "DEV", "--github-repo", "o/r"}, "start Epic", "Started run 7 for Epic."},
		{[]string{"status"}, "status latest", "Run 7 table"},
		{[]string{"status", "--run", "4"}, "status 4", "Run 7 table"},
		{[]string{"status", "--tickets"}, "tickets latest", "DEV-1  review  #4"},
		{[]string{"stop", "--run", "7"}, "stop 7", "Run 7 is stopping."},
		{[]string{"inbox"}, "inbox latest", "merge  DEV-1  pull request #4 is open"},
		{[]string{"questions", "--run", "3"}, "questions 3", "#2 builder-1 to operator (open): which db?"},
		{[]string{"approval", "request", "DEV-1", "--reviewer", "ann"}, "approval latest DEV-1 ann", "Asked ann to approve DEV-1's pull request."},
		{[]string{"resume", "DEV-1", "the base is fixed"}, "resume latest DEV-1 operator the base is fixed false",
			"Resumed DEV-1: it is back in Todo, and the next run resumes session sess-1 with your note."},
		{[]string{"resume", "DEV-1", "--confirm", "--run", "4"}, "resume 4 DEV-1 operator  true", "Resumed DEV-1"},
		{[]string{"rework", "DEV-1", "rename the flag"}, "rework latest DEV-1 operator rename the flag",
			"Sent DEV-1 back to its builder: pull request #4 in run 7 gets round 1 of 2 with your note at the run's next poll."},
		{[]string{"rework", "DEV-1", "rename the flag", "--run", "4"}, "rework 4 DEV-1 operator rename the flag", "Sent DEV-1 back"},
		{[]string{"hold", "DEV-1", "wrong approach"}, "hold latest DEV-1 operator wrong approach",
			"Holding DEV-1 in run 7: it was building; the run stops its builder at its next poll, keeps its work and holds it. afm resume DEV-1 brings it back."},
		{[]string{"hold", "DEV-1", "wrong approach", "--run", "4"}, "hold 4 DEV-1 operator wrong approach", "Holding DEV-1 in run 7"},
		{[]string{"drop", "DEV-1", "closed as WONT DO"}, "drop latest DEV-1 operator closed as WONT DO",
			"Dropping DEV-1 from run 7: it was held; the run takes it out at its next poll. The tracker is not changed."},
		{[]string{"drop", "DEV-2", "superseded", "--run", "4"}, "drop 4 DEV-2 operator superseded",
			"DEV-2 has pull request #9 open, so the run asks in the inbox at its next poll"},
		{[]string{"repair", "release", "o/r", "a gate no ticket can fix"}, "repair release o/r operator a gate no ticket can fix",
			"Released o/r: its tickets no longer wait for the fix BILL-1. main stays red, and afm merges nothing into it until it is green."},
		{[]string{"first", "--run", "7", "DEV-1"}, "first 7 [DEV-1] operator clear=false",
			"Marked DEV-1 first in run 7: each takes the next free builder ahead of the rest of the run. First now: DEV-1, DEV-2."},
		{[]string{"first", "DEV-2", "DEV-1", "--run", "7"}, "first 7 [DEV-2 DEV-1] operator clear=false", "Marked DEV-2, DEV-1 first in run 7"},
		{[]string{"first", "--clear", "--run", "7", "DEV-1"}, "first 7 [DEV-1] operator clear=true",
			"Cleared the first mark on DEV-1 in run 7. First now: none."},
		{[]string{"say", "builder-1", "use", "sqlite"}, "say latest builder-1 use sqlite false", "Sent message 3 to builder-1."},
		{[]string{"say", "--queue", "builder-1", "later"}, "say latest builder-1 later true", "Sent message 3 to builder-1."},
		{[]string{"reply", "--run", "30", "39", "in", "docs/map.md"}, "reply 30 39 in docs/map.md",
			"Sent message 40 to builder-DEV-383, answering message 39."},
		{[]string{"report"}, "report latest", "Run 7 report"},
		{[]string{"report", "--markdown", "--run", "4"}, "report 4", "# Run 7: Epic"},
		{[]string{"report", "--week"}, "week report", "Week to 29 Nov"},
		{[]string{"report", "--week", "--markdown"}, "week report", "# Week to 29 Nov"},
		{[]string{"report", "--epic", "ORBIT"}, "epic performance ORBIT", "Epic ORBIT: performance"},
		{[]string{"report", "--epic", "ORBIT", "--markdown"}, "epic performance ORBIT", "# Epic ORBIT: performance"},
		{[]string{"gc"}, "gc false", "Removed leftovers of DEV-2."},
		{[]string{"gc", "--dry-run"}, "gc true", "Would remove leftovers of DEV-2."},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			b := &apiBackend{}
			a, stdout, stderr := apiApp(t, b)
			if code := a.Run(context.Background(), tt.args); code != exitOK {
				t.Fatalf("exit %d, stderr %q", code, stderr.String())
			}
			if calls := sent(b.seen()); len(calls) != 1 || calls[0] != tt.wantCall {
				t.Fatalf("API calls = %q, want [%q]", b.seen(), tt.wantCall)
			}
			if !strings.Contains(stdout.String(), tt.wantOut) {
				t.Fatalf("stdout %q does not contain %q", stdout.String(), tt.wantOut)
			}
		})
	}
}

func TestAPICommandsSayWhenThereIsNothing(t *testing.T) {
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"inbox"}, "Nothing needs you."},
		{[]string{"questions"}, "No questions."},
		{[]string{"status", "--tickets"}, "No tickets."},
		{[]string{"gc", "--dry-run"}, "Nothing to clean up."},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			a, stdout, stderr := apiApp(t, &apiBackend{empty: true})
			if code := a.Run(context.Background(), tt.args); code != exitOK {
				t.Fatalf("exit %d, stderr %q", code, stderr.String())
			}
			if !strings.Contains(stdout.String(), tt.want) {
				t.Fatalf("stdout %q, want %q", stdout.String(), tt.want)
			}
		})
	}
}

func TestStartSendsTheRunsOptionsWithTheVersionAndAbsolutePaths(t *testing.T) {
	b := &apiBackend{}
	a, _, stderr := apiApp(t, b)
	args := []string{"start", "--project", "Epic", "--team", "DEV", "--github-repo", "o/r", "--repo", ".", "--worktrees", "wt", "--builders", "3"}
	if code := a.Run(context.Background(), args); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	o := b.start
	if o.Version != "v9" || o.Builders != 3 || o.Team != "DEV" {
		t.Fatalf("options = %+v", o)
	}
	if !strings.HasPrefix(o.Repo, "/") || !strings.HasPrefix(o.Worktrees, "/") || !strings.HasSuffix(o.Worktrees, "/wt") {
		t.Fatalf("paths are not absolute: repo %q, worktrees %q", o.Repo, o.Worktrees)
	}
}

// afm start --ticket needs no --project: the server takes it from the
// tickets. With no tickets it is still required.
func TestStartNeedsAProjectOnlyWithoutTickets(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		code    int
		wantOut string
		wantErr string
	}{
		{"tickets with no project", []string{"--ticket", "XY-4573"}, exitOK, "Started run 7 for its tickets.", ""},
		{"tickets under two epics", []string{"--ticket", "XY-4573", "--ticket", "XY-12"}, exitOK, "Started run 7 for its tickets.", ""},
		{"no tickets and no project", nil, exitUsage, "", "--project is required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &apiBackend{}
			a, stdout, stderr := apiApp(t, b)
			args := append([]string{"start", "--team", "DEV", "--github-repo", "o/r"}, tt.args...)
			if code := a.Run(context.Background(), args); code != tt.code {
				t.Fatalf("exit %d, stderr %q; want %d", code, stderr.String(), tt.code)
			}
			if !strings.Contains(stdout.String(), tt.wantOut) || !strings.Contains(stderr.String(), tt.wantErr) {
				t.Errorf("stdout %q, stderr %q; want %q and %q", stdout.String(), stderr.String(), tt.wantOut, tt.wantErr)
			}
		})
	}
}

func TestGCSendsItsOptions(t *testing.T) {
	b := &apiBackend{}
	a, _, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"gc", "--keep", "48h", "--repo", "."}); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if b.gc.Keep != 48*time.Hour || !strings.HasPrefix(b.gc.Repo, "/") || b.gc.Base != "" || b.gc.Remote != "origin" {
		t.Fatalf("gc options = %+v", b.gc)
	}
}

// lockedBuffer is a buffer a test may read while a command writes to it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p) //nolint:wrapcheck // a bytes.Buffer never fails
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func TestWatchPrintsEventsAsTheyCome(t *testing.T) {
	b := &apiBackend{}
	a, _, stderr := apiApp(t, b)
	stdout := &lockedBuffer{}
	a.Stdout = stdout
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int)
	go func() { done <- a.Run(ctx, []string{"watch", "--run", "7"}) }()
	deadline := time.After(5 * time.Second)
	for !strings.Contains(stdout.String(), "building") {
		select {
		case <-deadline:
			cancel()
			t.Fatalf("no event printed; stdout %q, stderr %q", stdout.String(), stderr.String())
		case <-time.After(5 * time.Millisecond):
		}
	}
	cancel()
	if code := <-done; code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	at := time.Date(2026, 11, 26, 9, 30, 0, 0, time.UTC).Local().Format(time.TimeOnly)
	if want := at + "  ticket_state  DEV-1  building"; !strings.Contains(stdout.String(), want) {
		t.Fatalf("stdout %q, want %q", stdout.String(), want)
	}
}

func TestAPICommandUsageErrorsCallNothing(t *testing.T) {
	tests := [][]string{
		{"start"},
		{"start", "--project", "E", "--team", "T", "--github-repo", "o/r", "extra"},
		{"status", "--run", "x"},
		{"status", "extra"},
		{"stop", "--run", "0"},
		{"inbox", "extra"},
		{"questions", "--nope"},
		{"approval"},
		{"approval", "grant", "DEV-1"},
		{"approval", "request", "DEV-1"},
		{"approval", "request", "--reviewer", "ann"},
		{"merge"},
		{"merge", "DEV-1", "DEV-2"},
		{"merge", "--method", "rebase", "DEV-1"}, // never rebase
		{"merge", "--nope"},
		{"resume"},
		{"resume", "DEV-1", "a note", "another"},
		{"rework"},
		{"rework", "DEV-1"},
		{"rework", "DEV-1", "  "},
		{"rework", "DEV-1", "a note", "another"},
		{"hold"},
		{"hold", "DEV-1"},
		{"hold", "DEV-1", "  "},
		{"hold", "DEV-1", "a reason", "another"},
		{"drop"},
		{"drop", "DEV-1"},
		{"drop", "DEV-1", "  "},
		{"drop", "DEV-1", "a reason", "another"},
		{"repair"},
		{"repair", "release", "o/r"},
		{"repair", "release", "o/r", "  "},
		{"repair", "release", "DEV-1", "not a repo"},
		{"repair", "end", "o/r", "a reason"},
		{"repair", "release", "o/r", "a reason", "another"},
		{"first"},
		{"first", "DEV-1"}, // the run is named, never guessed
		{"first", "--run", "latest", "DEV-1"},
		{"first", "--run", "7"},
		{"first", "--run", "7", "a b"},
		{"say", "builder-1"},
		{"say"},
		{"reply", "39"},
		{"reply", "x", "hi"},
		{"reply"},
		{"watch", "--after", "-1"},
		{"report", "extra"},
		{"report", "--week", "--run", "4"},          // a week spans runs
		{"report", "--epic", "ORBIT", "--run", "4"}, // an epic spans runs
		{"report", "--epic", "ORBIT", "--week"},
		{"gc", "extra"},
	}
	for _, args := range tests {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			b := &apiBackend{}
			a, _, stderr := apiApp(t, b)
			if code := a.Run(context.Background(), args); code != exitUsage {
				t.Fatalf("exit %d, want %d (stderr %q)", code, exitUsage, stderr.String())
			}
			if len(b.seen()) != 0 {
				t.Fatalf("API was called: %q", b.seen())
			}
		})
	}
}

func TestAPICommandsReportTheServersRefusal(t *testing.T) {
	for _, args := range [][]string{{"status"}, {"merge", "DEV-1"}, {"watch"}, {"start", "--project", "E", "--team", "T", "--github-repo", "o/r"}} {
		t.Run(args[0], func(t *testing.T) {
			a, _, stderr := apiApp(t, &apiBackend{err: fmt.Errorf("DEV-1 has no approval: %w", api.ErrConflict)})
			if code := a.Run(context.Background(), args); code != exitFailed {
				t.Fatalf("exit %d, want %d", code, exitFailed)
			}
			if !strings.Contains(stderr.String(), "afm "+args[0]+": ") || !strings.Contains(stderr.String(), "has no approval") {
				t.Fatalf("stderr %q", stderr.String())
			}
		})
	}
}

func TestAPICommandsReportAMissingServer(t *testing.T) {
	var stderr bytes.Buffer
	a := App{Stdout: &bytes.Buffer{}, Stderr: &stderr,
		Connect: func(string) (*api.Client, error) {
			return nil, errors.New("no API token; start the server with afm serve")
		}}
	if code := a.Run(context.Background(), []string{"inbox"}); code != exitFailed || !strings.Contains(stderr.String(), "afm serve") {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
}

func TestServeCommand(t *testing.T) {
	var got ServeOptions
	var stderr bytes.Buffer
	a := App{Stdout: &bytes.Buffer{}, Stderr: &stderr, Version: "v9",
		ServeFn: func(_ context.Context, o ServeOptions) error { got = o; return nil }}
	if code := a.Run(context.Background(), []string{"serve", "--addr", "127.0.0.1:9", "--store", "/s.db", "--token-file", "/t"}); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if got != (ServeOptions{Addr: "127.0.0.1:9", Store: "/s.db", TokenFile: "/t", Version: "v9"}) {
		t.Fatalf("options = %+v, want no pack when none is given", got)
	}
	if code := a.Run(context.Background(), []string{"serve", "--pack", "/packs/acme"}); code != exitOK || got.Pack != "/packs/acme" {
		t.Fatalf("exit %d, options %+v; want the pack", code, got)
	}
	a.ServeFn = func(context.Context, ServeOptions) error { return errors.New("port taken") }
	if code := a.Run(context.Background(), []string{"serve"}); code != exitFailed || !strings.Contains(stderr.String(), "afm serve: port taken") {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if code := a.Run(context.Background(), []string{"serve", "extra"}); code != exitUsage {
		t.Fatalf("exit %d, want usage", code)
	}
}
