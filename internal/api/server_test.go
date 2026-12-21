package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const testToken = "s3cret-token"

// fakeBackend records every call and answers from its fields, so the tests
// see exactly what the server asked of it.
type fakeBackend struct {
	mu     sync.Mutex
	calls  []string
	events []Event
	err    error
	latest int64 // the run "latest" names; events with no run are every run's
	noRuns bool  // "latest" names no run until setLatest, as on a new server
	empty  bool  // Questions and Inbox find nothing, as a real backend returns it: a nil slice
}

func (f *fakeBackend) setLatest(id int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.latest, f.noRuns = id, false
}

func (f *fakeBackend) ResolveRun(_ context.Context, run RunRef) (RunRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if run == Latest && f.noRuns {
		return 0, fmt.Errorf("no runs yet: %w", ErrNotFound)
	}
	if run == Latest {
		return RunRef(f.latest), f.err
	}
	return run, f.err
}

func (f *fakeBackend) record(format string, args ...any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fmt.Sprintf(format, args...))
	return f.err
}

func (f *fakeBackend) lastCall() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		return ""
	}
	return f.calls[len(f.calls)-1]
}

func (f *fakeBackend) addEvent(e Event) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, e)
}

func (f *fakeBackend) StartRun(_ context.Context, o RunOptions) (Run, error) {
	return Run{ID: 7, Epic: o.Project, State: "running"}, f.record("start %s", o.Project)
}

func (f *fakeBackend) Plan(_ context.Context, o PlanOptions) (PlanResult, error) {
	return PlanResult{Text: "the plan"}, f.record("plan %s %s", o.Mode, o.Project)
}

func (f *fakeBackend) Runs(context.Context) ([]RunSummary, error) {
	return []RunSummary{{Run: Run{ID: 7}, Tickets: 2, Merged: 1}}, f.record("runs")
}

func (f *fakeBackend) RunStatus(_ context.Context, run RunRef) (Status, error) {
	return Status{Run: Run{ID: 7}, Text: "the table"}, f.record("status %s", run)
}

func (f *fakeBackend) StopRun(_ context.Context, run RunRef) (Run, error) {
	return Run{ID: 7, State: "stopping"}, f.record("stop %s", run)
}

func (f *fakeBackend) Tickets(_ context.Context, run RunRef) ([]Ticket, error) {
	return []Ticket{{Key: "DEV-1"}}, f.record("tickets %s", run)
}

func (f *fakeBackend) Ticket(_ context.Context, run RunRef, key string) (Ticket, error) {
	return Ticket{Key: key}, f.record("ticket %s %s", run, key)
}

func (f *fakeBackend) Questions(_ context.Context, run RunRef) ([]Question, error) {
	if f.empty {
		return nil, f.record("questions %s", run)
	}
	return []Question{{ID: 1, Body: "which?"}}, f.record("questions %s", run)
}

func (f *fakeBackend) Inbox(_ context.Context, run RunRef) ([]InboxItem, error) {
	if f.empty {
		return nil, f.record("inbox %s", run)
	}
	return []InboxItem{{Kind: "merge", Subject: "DEV-1"}}, f.record("inbox %s", run)
}

func (f *fakeBackend) RequestApproval(_ context.Context, run RunRef, key, reviewer string) error {
	return f.record("approval %s %s %s", run, key, reviewer)
}

func (f *fakeBackend) Merge(_ context.Context, run RunRef, key string, o MergeOptions) (MergeResult, error) {
	return MergeResult{Ticket: key, PR: 4, Commit: "c1"}, f.record("merge %s %s %s %s", run, key, o.GitHubRepo, o.Method)
}

func (f *fakeBackend) Resume(_ context.Context, run RunRef, key string, o ResumeOptions) (ResumeResult, error) {
	return ResumeResult{Ticket: key, By: o.By, Note: o.Note}, f.record("resume %s %s %s %s %v", run, key, o.By, o.Note, o.Confirm)
}

func (f *fakeBackend) Say(_ context.Context, run RunRef, agent string, o SayOptions) (Message, error) {
	return Message{ID: 3, To: agent, Body: o.Body}, f.record("say %s %s %s %v", run, agent, o.Body, o.Queue)
}

func (f *fakeBackend) Reply(_ context.Context, run RunRef, id int64, o SayOptions) (Message, error) {
	return Message{ID: 40, To: "builder-1", Body: o.Body}, f.record("reply %s %d %s", run, id, o.Body)
}

func (f *fakeBackend) Events(_ context.Context, run RunRef, after int64) ([]Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if run == Latest {
		run = RunRef(f.latest)
	}
	var out []Event
	for _, e := range f.events {
		if e.ID > after && (e.RunID == 0 || e.RunID == int64(run)) {
			out = append(out, e)
		}
	}
	return out, f.err
}

func (f *fakeBackend) Report(_ context.Context, run RunRef) (Report, error) {
	return Report{Run: Run{ID: 7}, Text: "the report"}, f.record("report %s", run)
}

func (f *fakeBackend) WeekReport(context.Context) (WeekReport, error) {
	return WeekReport{Merged: 3, Text: "the week"}, f.record("week report")
}

func (f *fakeBackend) EpicPerformance(_ context.Context, epic string) (EpicPerformance, error) {
	return EpicPerformance{Epic: epic, Text: "the epic"}, f.record("epic performance %s", epic)
}

func (f *fakeBackend) GC(_ context.Context, o GCOptions) (GCResult, error) {
	return GCResult{DryRun: o.DryRun, Removed: []string{"DEV-2"}}, f.record("gc %v %s", o.DryRun, o.Repo)
}

func (f *fakeBackend) Resources(_ context.Context, run RunRef) (Sample, error) {
	return Sample{RunID: 7, Tickets: []TicketUsage{{Ticket: "DEV-1", Usage: ResourceUsage{MemoryBytes: 2048}}}}, f.record("resources %s", run)
}

func (f *fakeBackend) RunResources(_ context.Context, run RunRef) (RunResources, error) {
	return RunResources{RunID: 7, Samples: 2, Tickets: []TicketPeak{{Ticket: "DEV-1", PeakMemory: 4096}}}, f.record("run resources %s", run)
}

func newTestServer(t *testing.T, b Backend) *httptest.Server {
	t.Helper()
	s, err := NewServer(b, ServerConfig{Token: testToken, Poll: 5 * time.Millisecond})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return ts
}

func TestNewServerNeedsAToken(t *testing.T) {
	if _, err := NewServer(&fakeBackend{}, ServerConfig{}); err == nil {
		t.Fatal("NewServer with no token: want an error")
	}
	if _, err := NewServer(nil, ServerConfig{Token: "t"}); err == nil {
		t.Fatal("NewServer with no backend: want an error")
	}
}

func TestServerRefusesCallsWithoutTheToken(t *testing.T) {
	b := &fakeBackend{}
	ts := newTestServer(t, b)
	routes := []struct{ method, path string }{
		{"POST", "/runs"},
		{"POST", "/plans"},
		{"GET", "/projects/afm/ready"},
		{"GET", "/runs/latest"},
		{"POST", "/runs/latest/stop"},
		{"POST", "/runs/6/tickets"},
		{"GET", "/runs/latest/report"},
		{"GET", "/reports/week"},
		{"GET", "/reports/epic/ORBIT"},
		{"GET", "/tickets"},
		{"GET", "/tickets/DEV-1"},
		{"POST", "/tickets/DEV-1/approval-request"},
		{"POST", "/tickets/DEV-1/merge"},
		{"POST", "/tickets/DEV-1/resume"},
		{"GET", "/questions"},
		{"GET", "/inbox"},
		{"POST", "/agents/builder-1/messages"},
		{"POST", "/messages/39/reply"},
		{"GET", "/events"},
		{"POST", "/gc"},
		{"GET", "/projects"},
		{"POST", "/projects"},
		{"GET", "/projects/afm"},
		{"GET", "/projects/afm/settings"},
		{"PUT", "/projects/afm/settings"},
		{"GET", "/tickets/DEV-1/agents"},
		{"GET", "/agents/s-1/output"},
		{"GET", "/runs/latest/log"},
		{"GET", "/nowhere"},
	}
	headers := map[string]string{
		"no header":    "",
		"wrong token":  "Bearer not-the-token",
		"not bearer":   "Basic " + testToken,
		"token prefix": "Bearer " + testToken[:4],
	}
	for _, r := range routes {
		t.Run(r.method+" "+r.path, func(t *testing.T) {
			for name, h := range headers {
				if got := send(t, ts, r.method, r.path, h, "{}"); got.code != http.StatusUnauthorized {
					t.Errorf("%s: status = %d, want 401", name, got.code)
				}
			}
		})
	}
	if len(b.calls) != 0 {
		t.Fatalf("backend was called without the token: %v", b.calls)
	}
}

// answer is what a call got back, read in full.
type answer struct {
	code        int
	contentType string
	body        string
}

// send makes one call with auth as its Authorization header, if not empty.
func send(t *testing.T, ts *httptest.Server, method, path, auth, body string) answer {
	t.Helper()
	req, _ := http.NewRequestWithContext(t.Context(), method, ts.URL+path, strings.NewReader(body))
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return answer{code: resp.StatusCode, contentType: resp.Header.Get("Content-Type"), body: strings.TrimSpace(string(b))}
}

func call(t *testing.T, ts *httptest.Server, method, path, body string) answer {
	t.Helper()
	return send(t, ts, method, path, "Bearer "+testToken, body)
}

func TestServerRoutesEachCallToTheBackend(t *testing.T) {
	tests := []struct {
		method, path, body string
		wantCall           string
		wantBody           string
	}{
		{"POST", "/runs", runBody(t, validRun()), "start Epic", `"epic":"Epic"`},
		{"POST", "/plans", `{"Mode":"show","Project":"Epic"}`, "plan show Epic", `"text":"the plan"`},
		{"GET", "/runs", "", "runs", `"merged":1`},
		{"GET", "/runs/latest", "", "status latest", `"text":"the table"`},
		{"GET", "/runs/4", "", "status 4", `"text":"the table"`},
		{"POST", "/runs/4/stop", "", "stop 4", `"state":"stopping"`},
		{"GET", "/runs/4/report", "", "report 4", `"text":"the report"`},
		{"GET", "/reports/week", "", "week report", `"text":"the week"`},
		{"GET", "/reports/epic/ORBIT", "", "epic performance ORBIT", `"text":"the epic"`},
		{"GET", "/tickets", "", "tickets latest", `"key":"DEV-1"`},
		{"GET", "/tickets?run=4", "", "tickets 4", `"key":"DEV-1"`},
		{"GET", "/tickets/DEV-9?run=4", "", "ticket 4 DEV-9", `"key":"DEV-9"`},
		{"POST", "/tickets/DEV-9/approval-request", `{"reviewer":"ann"}`, "approval latest DEV-9 ann", `"reviewer":"ann"`},
		{"POST", "/tickets/DEV-9/merge?run=4", "", "merge 4 DEV-9  ", `"commit":"c1"`},
		{"POST", "/tickets/DEV-9/merge", `{"github_repo":"o/r","method":"merge"}`, "merge latest DEV-9 o/r merge", `"pr":4`},
		{"POST", "/tickets/DEV-9/resume?run=4", `{"note":"try v2","by":"ana"}`, "resume 4 DEV-9 ana try v2 false", `"note":"try v2"`},
		{"POST", "/tickets/DEV-9/resume", `{"confirm":true}`, "resume latest DEV-9 afm ui  true", `"ticket":"DEV-9"`},
		{"GET", "/questions", "", "questions latest", `"body":"which?"`},
		{"GET", "/inbox", "", "inbox latest", `"kind":"merge"`},
		{"POST", "/agents/builder-1/messages", `{"body":"hello"}`, "say latest builder-1 hello false", `"to":"builder-1"`},
		{"POST", "/agents/builder-1/messages?run=4", `{"body":"later","queue":true}`, "say 4 builder-1 later true", `"body":"later"`},
		{"POST", "/messages/39/reply?run=30", `{"body":"in docs/map.md"}`, "reply 30 39 in docs/map.md", `"to":"builder-1"`},
		{"POST", "/gc", `{"dry_run":true,"repo":"/r"}`, "gc true /r", `"removed":["DEV-2"]`},
		{"GET", "/resources", "", "resources latest", `"memory_bytes":2048`},
		{"GET", "/resources?run=4", "", "resources 4", `"ticket":"DEV-1"`},
		{"GET", "/runs/4/resources", "", "run resources 4", `"peak_memory_bytes":4096`},
	}
	for _, tt := range tests {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			b := &fakeBackend{}
			ts := newTestServer(t, b)
			got := call(t, ts, tt.method, tt.path, tt.body)
			if got.code != http.StatusOK || got.contentType != "application/json" {
				t.Fatalf("status = %d, Content-Type %q, body %s", got.code, got.contentType, got.body)
			}
			if c := b.lastCall(); c != tt.wantCall {
				t.Fatalf("backend call = %q, want %q", c, tt.wantCall)
			}
			if !strings.Contains(got.body, tt.wantBody) {
				t.Fatalf("body %s does not contain %s", got.body, tt.wantBody)
			}
		})
	}
}

func TestServerRefusesBadRequests(t *testing.T) {
	tests := []struct {
		method, path, body string
		want               int
	}{
		{"POST", "/runs", `not json`, http.StatusBadRequest},
		{"POST", "/plans", `not json`, http.StatusBadRequest},
		{"GET", "/runs/abc", "", http.StatusBadRequest},
		{"GET", "/runs/0", "", http.StatusBadRequest},
		{"GET", "/tickets?run=x", "", http.StatusBadRequest},
		{"POST", "/tickets/DEV-9/approval-request", `{}`, http.StatusBadRequest},
		{"POST", "/agents/builder-1/messages", `{"body":""}`, http.StatusBadRequest},
		{"POST", "/messages/39/reply", `{"body":" "}`, http.StatusBadRequest},
		{"POST", "/messages/x/reply", `{"body":"hi"}`, http.StatusBadRequest},
		{"POST", "/gc", `[`, http.StatusBadRequest},
		// Rebasing rewrites the branch's commits, so afm never offers it.
		{"POST", "/tickets/DEV-9/merge", `{"method":"rebase"}`, http.StatusBadRequest},
		{"GET", "/events?after=x", "", http.StatusBadRequest},
		{"GET", "/nowhere", "", http.StatusNotFound},
		{"DELETE", "/runs/4", "", http.StatusMethodNotAllowed},
	}
	for _, tt := range tests {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			b := &fakeBackend{}
			ts := newTestServer(t, b)
			if got := call(t, ts, tt.method, tt.path, tt.body); got.code != tt.want {
				t.Fatalf("status = %d, want %d (body %s)", got.code, tt.want, got.body)
			}
			if len(b.calls) != 0 {
				t.Fatalf("backend was called: %v", b.calls)
			}
		})
	}
}

func TestServerMapsBackendErrors(t *testing.T) {
	tests := []struct {
		err  error
		want int
	}{
		{fmt.Errorf("run 9: %w", ErrNotFound), http.StatusNotFound},
		{fmt.Errorf("not running here: %w", ErrConflict), http.StatusConflict},
		{fmt.Errorf("--project is required: %w", ErrInvalid), http.StatusBadRequest},
		{errors.New("disk on fire"), http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.err.Error(), func(t *testing.T) {
			ts := newTestServer(t, &fakeBackend{err: tt.err})
			got := call(t, ts, "GET", "/runs/latest", "")
			if got.code != tt.want {
				t.Fatalf("status = %d, want %d", got.code, tt.want)
			}
			var e struct{ Error string }
			if err := json.Unmarshal([]byte(got.body), &e); err != nil || e.Error != tt.err.Error() {
				t.Fatalf("body %s: want error %q", got.body, tt.err)
			}
		})
	}
}

// readEvent reads one server-sent event, skipping keep-alive comments.
func readEvent(t *testing.T, r *bufio.Reader) (id, kind, data string) {
	t.Helper()
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("read event: %v", err)
		}
		line = strings.TrimRight(line, "\n")
		switch {
		case line == "" && id != "":
			return id, kind, data
		case strings.HasPrefix(line, "id: "):
			id = strings.TrimPrefix(line, "id: ")
		case strings.HasPrefix(line, "event: "):
			kind = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			data = strings.TrimPrefix(line, "data: ")
		}
	}
}

// openStream opens an event stream with the token and lastID, if not empty,
// as Last-Event-ID. The stream closes when the test ends.
func openStream(t *testing.T, ts *httptest.Server, path, lastID string) *bufio.Reader {
	t.Helper()
	req, _ := http.NewRequestWithContext(t.Context(), "GET", ts.URL+path, nil)
	req.Header.Set("Authorization", "Bearer "+testToken)
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("Content-Type = %q", ct)
	}
	return bufio.NewReader(resp.Body)
}

func TestEventsStreamLive(t *testing.T) {
	b := &fakeBackend{}
	b.addEvent(Event{ID: 1, Kind: "ticket_state", Subject: "DEV-1", Body: "building"})
	ts := newTestServer(t, b)
	r := openStream(t, ts, "/events", "")
	if id, kind, _ := readEvent(t, r); id != "1" || kind != "ticket_state" {
		t.Fatalf("first event = %s %s", id, kind)
	}
	// An event added after the stream opened still arrives on it.
	b.addEvent(Event{ID: 2, Kind: "pr_opened", Subject: "DEV-1", Body: "#4"})
	id, kind, data := readEvent(t, r)
	if id != "2" || kind != "pr_opened" {
		t.Fatalf("live event = %s %s", id, kind)
	}
	var e Event
	if err := json.Unmarshal([]byte(data), &e); err != nil || e.Body != "#4" {
		t.Fatalf("data %s: %v", data, err)
	}
}

// A stream opened on the latest run follows that run, so a newer run
// starting does not switch what a watcher sees.
func TestEventsOnTheLatestRunStayOnThatRun(t *testing.T) {
	b := &fakeBackend{latest: 7}
	b.addEvent(Event{ID: 1, RunID: 7, Kind: "a"})
	r := openStream(t, newTestServer(t, b), "/events", "")
	if id, _, _ := readEvent(t, r); id != "1" {
		t.Fatalf("first event = %s", id)
	}
	b.setLatest(8)
	b.addEvent(Event{ID: 2, RunID: 8, Kind: "newer-run"})
	b.addEvent(Event{ID: 3, RunID: 7, Kind: "same-run"})
	if id, kind, _ := readEvent(t, r); id != "3" || kind != "same-run" {
		t.Fatalf("next event = %s %s, want run 7's event 3", id, kind)
	}
}

// TestEventsOnTheLatestRunWaitForTheFirstRun: a server with no runs yet
// keeps a stream on the latest run open, and sends the first run's events
// once it starts, rather than refusing it. Every screen follows that
// stream, and a refusal had each one try again every few seconds, logging
// an error in the browser each time.
func TestEventsOnTheLatestRunWaitForTheFirstRun(t *testing.T) {
	b := &fakeBackend{noRuns: true}
	r := openStream(t, newTestServer(t, b), "/events", "")
	b.addEvent(Event{ID: 1, RunID: 4, Kind: "first-run"})
	b.addEvent(Event{ID: 2, RunID: 5, Kind: "other-run"})
	b.setLatest(4)
	if id, kind, _ := readEvent(t, r); id != "1" || kind != "first-run" {
		t.Fatalf("first event = %s %s, want run 4's event 1", id, kind)
	}
	b.setLatest(5)
	b.addEvent(Event{ID: 3, RunID: 4, Kind: "first-run-again"})
	if id, kind, _ := readEvent(t, r); id != "3" || kind != "first-run-again" {
		t.Fatalf("next event = %s %s, want run 4's event 3: the stream stays on the run it found", id, kind)
	}
}

func TestEventsOnAnUnknownRunAre404(t *testing.T) {
	ts := newTestServer(t, &fakeBackend{err: fmt.Errorf("run 9: %w", ErrNotFound)})
	if got := call(t, ts, "GET", "/events?run=9", ""); got.code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", got.code)
	}
}

func TestEventsResumeAfterTheLastIDSeen(t *testing.T) {
	tests := []struct{ name, path, lastID string }{
		{"query", "/events?after=2", ""},
		{"header", "/events", "2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &fakeBackend{}
			for i := int64(1); i <= 3; i++ {
				b.addEvent(Event{ID: i, Kind: "k"})
			}
			r := openStream(t, newTestServer(t, b), tt.path, tt.lastID)
			if id, _, _ := readEvent(t, r); id != "3" {
				t.Fatalf("first event after 2 = %s", id)
			}
		})
	}
}

// TestEmptyListsAreArrays: a list with nothing in it is [], never null. On
// 28 Nov 2026 an empty inbox came back as null and the web UI, reading its
// length, went blank on the operator's first sign-in.
func TestEmptyListsAreArrays(t *testing.T) {
	ts := newTestServer(t, &fakeBackend{empty: true})
	for _, path := range []string{"/inbox", "/questions"} {
		if got := call(t, ts, "GET", path, ""); got.code != 200 || got.body != "[]" {
			t.Errorf("GET %s = %d %s, want 200 []", path, got.code, got.body)
		}
	}
}
