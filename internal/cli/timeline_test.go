package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// timelineAPI stands in for afm serve's two ticket calls. Each read of the
// timeline reveals one more step, and the ticket takes states[i] on the i-th
// read of the ticket, its last state from then on.
type timelineAPI struct {
	mu     sync.Mutex
	steps  []api.TimelineStep
	shown  int // steps the timeline has revealed so far
	states []string
	reads  int
	paths  []string
}

func (f *timelineAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+cliToken {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	f.paths = append(f.paths, r.URL.Path+"?"+r.URL.RawQuery)
	switch r.URL.Path {
	case "/tickets/DEV-1/timeline":
		if f.shown < len(f.steps) {
			f.shown++
		}
		_ = json.NewEncoder(w).Encode(f.steps[:f.shown])
	case "/tickets/DEV-1":
		st := f.states[min(f.reads, len(f.states)-1)]
		f.reads++
		_ = json.NewEncoder(w).Encode(api.Ticket{Key: "DEV-1", RunID: 7, State: st})
	default:
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "no such ticket"})
	}
}

func timelineApp(t *testing.T, f *timelineAPI) (App, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	ts := httptest.NewServer(f)
	t.Cleanup(ts.Close)
	var stdout, stderr bytes.Buffer
	a := App{Stdout: &stdout, Stderr: &stderr,
		Connect: func(string) (*api.Client, error) { return api.NewClient(ts.URL, cliToken, nil) }}
	return a, &stdout, &stderr
}

var stepAt = time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)

func step(minute int, actor api.Actor, title string) api.TimelineStep {
	return api.TimelineStep{At: stepAt.Add(time.Duration(minute) * time.Minute), Kind: "build", Title: title, Detail: "A sentence.", Actor: actor}
}

func at(minute int) string {
	return stepAt.Add(time.Duration(minute) * time.Minute).Local().Format(time.DateTime)
}

func TestTimelinePrintsEachStepWithWhoDidIt(t *testing.T) {
	tests := []struct {
		name  string
		actor api.Actor
		who   string
	}{
		{"builder", api.Actor{Kind: api.ActorAgent, Role: "builder", Name: "builder-1"}, "builder"},
		{"QA", api.Actor{Kind: api.ActorAgent, Role: "qa", Name: "qa-1"}, "QA"},
		{"reviewer", api.Actor{Kind: api.ActorAgent, Role: "reviewer"}, "reviewer"},
		{"architect", api.Actor{Kind: api.ActorAgent, Role: "architect"}, "architect"},
		{"DB agent", api.Actor{Kind: api.ActorAgent, Role: "db"}, "DB agent"},
		{"afm", api.Actor{Kind: api.ActorAFM}, "afm"},
		{"a person by name", api.Actor{Kind: api.ActorPerson, Name: "naresh"}, "naresh"},
		{"a person with no name", api.Actor{Kind: api.ActorPerson}, "a person"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &timelineAPI{steps: []api.TimelineStep{step(1, tt.actor, "Did the thing")}, states: []string{"building"}}
			a, stdout, stderr := timelineApp(t, f)
			if code := a.Run(context.Background(), []string{"timeline", "DEV-1"}); code != exitOK {
				t.Fatalf("exit %d, stderr %q", code, stderr.String())
			}
			want := at(1) + "  " + tt.who + "  Did the thing\n"
			if stdout.String() != want {
				t.Fatalf("stdout = %q, want %q", stdout.String(), want)
			}
		})
	}
}

func TestTimelinePrintsStepsOldestFirst(t *testing.T) {
	afm := api.Actor{Kind: api.ActorAFM}
	f := &timelineAPI{
		// The API answers oldest first; a step out of order is still sorted.
		steps:  []api.TimelineStep{step(1, afm, "Queued"), step(3, afm, "Merged"), step(2, afm, "Pull request opened")},
		states: []string{"done"},
	}
	f.shown = 2 // the first read shows every step
	a, stdout, stderr := timelineApp(t, f)
	if code := a.Run(context.Background(), []string{"timeline", "--run", "7", "DEV-1"}); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	want := at(1) + "  afm  Queued\n" + at(2) + "  afm  Pull request opened\n" + at(3) + "  afm  Merged\n"
	if stdout.String() != want {
		t.Fatalf("stdout = %q, want %q", stdout.String(), want)
	}
	if len(f.paths) != 1 || f.paths[0] != "/tickets/DEV-1/timeline?run=7" {
		t.Fatalf("calls = %q, want one timeline call for run 7", f.paths)
	}
}

// The body is written out as the contract spells it, not encoded from the
// client's own types, so a client that disagrees with the server fails here.
func TestTimelineReadsTheContractsBody(t *testing.T) {
	body := `[{"at":"2026-11-29T09:01:00Z","kind":"build","title":"Build started","detail":"builder-DEV-1 started.",` +
		`"actor":{"kind":"agent","role":"builder","name":"builder-DEV-1"}},` +
		`{"at":"2026-11-29T09:02:00Z","kind":"merged","title":"Merged","detail":"Merged as c9.","actor":{"kind":"person","name":"naresh"}}]`
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/tickets/DEV-1/timeline" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(ts.Close)
	var stdout, stderr bytes.Buffer
	a := App{Stdout: &stdout, Stderr: &stderr, Connect: func(string) (*api.Client, error) { return api.NewClient(ts.URL, cliToken, nil) }}
	if code := a.Run(context.Background(), []string{"timeline", "DEV-1"}); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if want := at(1) + "  builder  Build started\n" + at(2) + "  naresh  Merged\n"; stdout.String() != want {
		t.Fatalf("stdout = %q, want %q", stdout.String(), want)
	}
}

func TestTimelineWithNoStepsSaysSo(t *testing.T) {
	a, stdout, _ := timelineApp(t, &timelineAPI{states: []string{"queued"}})
	if code := a.Run(context.Background(), []string{"timeline", "DEV-1"}); code != exitOK {
		t.Fatal("timeline with no steps failed")
	}
	if stdout.String() != "No steps yet.\n" {
		t.Fatalf("stdout = %q", stdout.String())
	}
}

func TestTimelineFollowEndsWhenTheTicketMerges(t *testing.T) {
	builder := api.Actor{Kind: api.ActorAgent, Role: "builder", Name: "builder-1"}
	person := api.Actor{Kind: api.ActorPerson, Name: "naresh"}
	f := &timelineAPI{
		steps: []api.TimelineStep{
			step(1, builder, "Started building"),
			step(2, builder, "Opened pull request #4"),
			step(3, person, "Merged pull request #4"),
		},
		// The look that finds the ticket merged also brings its merge step,
		// which follow prints before it ends.
		states: []string{"building", "review", "done"},
	}
	a, stdout, stderr := timelineApp(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if code := a.Run(ctx, []string{"timeline", "DEV-1", "--follow", "--every", "1ms"}); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if ctx.Err() != nil {
		t.Fatal("follow did not end on the merge")
	}
	want := at(1) + "  builder  Started building\n" +
		at(2) + "  builder  Opened pull request #4\n" +
		at(3) + "  naresh  Merged pull request #4\n" +
		"DEV-1 merged.\n"
	if stdout.String() != want {
		t.Fatalf("stdout = %q, want %q", stdout.String(), want)
	}
}

func TestTimelineFollowEndsWhenTheTicketIsHeldOrStalled(t *testing.T) {
	for _, state := range []string{"held", "stalled", "closed"} {
		t.Run(state, func(t *testing.T) {
			f := &timelineAPI{steps: []api.TimelineStep{step(1, api.Actor{Kind: api.ActorAFM}, "Held for a person")},
				states: []string{state}}
			a, stdout, stderr := timelineApp(t, f)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if code := a.Run(ctx, []string{"timeline", "--follow", "--every", "1ms", "DEV-1"}); code != exitOK {
				t.Fatalf("exit %d, stderr %q", code, stderr.String())
			}
			if !strings.HasSuffix(stdout.String(), "DEV-1 is "+state+".\n") {
				t.Fatalf("stdout = %q", stdout.String())
			}
		})
	}
}

func TestTimelineFollowStopsWhenInterrupted(t *testing.T) {
	f := &timelineAPI{states: []string{"building"}}
	a, _, stderr := timelineApp(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if code := a.Run(ctx, []string{"timeline", "--follow", "--every", "1ms", "DEV-1"}); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
}

func TestTimelineUsageErrorsCallNothing(t *testing.T) {
	for _, args := range [][]string{
		{"timeline"},
		{"timeline", "DEV-1", "DEV-2"},
		{"timeline", "--every", "0s", "--follow", "DEV-1"},
		{"timeline", "--run", "x", "DEV-1"},
		{"timeline", "--nope", "DEV-1"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			f := &timelineAPI{states: []string{"done"}}
			a, _, _ := timelineApp(t, f)
			if code := a.Run(context.Background(), args); code != exitUsage {
				t.Fatalf("exit %d, want %d", code, exitUsage)
			}
			if len(f.paths) != 0 {
				t.Fatalf("calls = %q, want none", f.paths)
			}
		})
	}
}

func TestTimelineReportsTheServersRefusal(t *testing.T) {
	a, _, stderr := timelineApp(t, &timelineAPI{states: []string{"done"}})
	if code := a.Run(context.Background(), []string{"timeline", "DEV-9"}); code != exitFailed {
		t.Fatalf("exit %d, want %d", code, exitFailed)
	}
	if !strings.Contains(stderr.String(), "no such ticket") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}
