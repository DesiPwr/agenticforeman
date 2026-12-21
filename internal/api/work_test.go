package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// workBackend answers the Work screen from its fixed part, and records the
// runs it was asked to stop.
type workBackend struct {
	*fakeBackend
	work    Work
	stopped []RunRef
}

func (w *workBackend) Work(context.Context) (Work, error) { return w.work, nil }

func (w *workBackend) StopRun(_ context.Context, run RunRef) (Run, error) {
	w.stopped = append(w.stopped, run)
	return Run{ID: int64(run), State: "stopped"}, nil
}

func ownWork() Work {
	return Work{
		Servers: []WorkServer{{Gauges: WorkGauges{Building: 1, Builders: 3, HeldApart: 1,
			Holds: []WorkHold{{Run: 2, Ticket: "T-2", Why: "waits for its blocker T-1"}}}}},
		Runs:     []WorkRun{{ID: 2, Epic: "E-1", State: "running", Tickets: 2}},
		Tickets:  []WorkTicket{{Run: 2, Key: "T-1", Stage: "building"}, {Run: 2, Key: "T-2", Stage: "queued", Waits: WaitPlan}},
		Agents:   []WorkAgent{{Run: 2, Ticket: "T-1", Role: "builder"}},
		Activity: []WorkEvent{{Run: 2, Ticket: "T-1", Text: "builder started", At: *at(3)}},
		Epics:    []WorkEpic{{Epic: "E-1", Stage: "building"}},
	}
}

func teamWork() Work {
	return Work{
		Servers:  []WorkServer{{Gauges: WorkGauges{Building: 2, Builders: 2}}},
		Runs:     []WorkRun{{ID: 7, Epic: "E-9", State: "running"}},
		Tickets:  []WorkTicket{{Run: 7, Key: "T-9", Stage: "review", Waits: "ci", Why: "CI runs on its head"}},
		Activity: []WorkEvent{{Run: 7, Ticket: "T-9", Text: "pull request opened", At: *at(5)}, {Run: 7, Ticket: "T-9", Text: "built", At: *at(1)}},
		Epics:    []WorkEpic{{Epic: "E-9"}},
	}
}

func serverOf[T any](xs []T, name func(T) string) []string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = name(x)
	}
	return out
}

// Work joins this server's part with every peer's, each entry saying its
// server; activity is one feed, newest first; a peer that does not answer
// is a server with its error and hides nothing else.
func TestWorkJoinsServers(t *testing.T) {
	t.Parallel()
	peer := newFeedServer(t, &workBackend{fakeBackend: &fakeBackend{}, work: teamWork()}, ServerConfig{Server: "team"})
	gone, err := NewClient("http://127.0.0.1:1", testToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	c := newFeedServer(t, &workBackend{fakeBackend: &fakeBackend{}, work: ownWork()}, ServerConfig{Server: "own", Peers: func(context.Context) []FeedPeer {
		return []FeedPeer{{Name: "team", Client: peer}, {Name: "gone", Client: gone}}
	}})
	w, err := c.Work(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	servers := serverOf(w.Servers, func(s WorkServer) string { return s.Name })
	if !slices.Equal(servers, []string{"own", "team", "gone"}) {
		t.Fatalf("servers = %v, want own, team, gone", servers)
	}
	if w.Servers[2].Error == "" || w.Servers[1].Error != "" || w.Servers[1].Gauges.Building != 2 {
		t.Errorf("servers = %+v; want team's gauges and gone's error", w.Servers)
	}
	tickets := serverOf(w.Tickets, func(x WorkTicket) string { return x.Server + "/" + x.Key })
	if !slices.Equal(tickets, []string{"own/T-1", "own/T-2", "team/T-9"}) {
		t.Errorf("tickets = %v", tickets)
	}
	if w.Runs[1].Server != "team" || w.Agents[0].Server != "own" || w.Epics[1].Server != "team" {
		t.Errorf("runs %+v, agents %+v, epics %+v; want each with its server", w.Runs, w.Agents, w.Epics)
	}
	feed := serverOf(w.Activity, func(e WorkEvent) string { return e.Server + " " + e.Text })
	if !slices.Equal(feed, []string{"team pull request opened", "own builder started", "team built"}) {
		t.Errorf("activity = %v, want one feed newest first", feed)
	}
	local, err := c.Work(t.Context(), true)
	if err != nil || len(local.Servers) != 1 || len(local.Tickets) != 2 {
		t.Errorf("local work = %+v, %v; want this server's part alone", local, err)
	}
}

// Every list is [] rather than null, so the screen never meets one.
func TestWorkListsAreNeverNull(t *testing.T) {
	t.Parallel()
	c := newFeedServer(t, &workBackend{fakeBackend: &fakeBackend{}}, ServerConfig{})
	resp, err := c.forward(t.Context(), http.MethodGet, "/work", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	for _, list := range []string{"servers", "runs", "tickets", "agents", "activity", "epics"} {
		if !strings.Contains(string(body), `"`+list+`":[`) {
			t.Errorf("GET /work = %s, want %s as a list", body, list)
		}
	}
}

// A server with no Work screen says so.
func TestWorkMissingIsNotFound(t *testing.T) {
	t.Parallel()
	c := newFeedServer(t, &fakeBackend{}, ServerConfig{})
	if _, err := c.Work(t.Context(), false); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want not found", err)
	}
}

// /servers/<name>/<path> is the named server's own call, made with its
// token, so a page reads and acts on another server's ticket; an unknown
// name is not found.
func TestServerCallReachesThePeer(t *testing.T) {
	t.Parallel()
	team := &workBackend{fakeBackend: &fakeBackend{}, work: teamWork()}
	peer := newFeedServer(t, team, ServerConfig{Server: "team"})
	own := &workBackend{fakeBackend: &fakeBackend{}}
	s, err := NewServer(own, ServerConfig{Token: testToken, Server: "own", Peers: func(context.Context) []FeedPeer {
		return []FeedPeer{{Name: "team", Client: peer}, {Name: "broken", Err: errors.New("no token file")}}
	}})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	call := func(method, path string) (int, string) {
		req, _ := http.NewRequestWithContext(t.Context(), method, ts.URL+path, nil)
		req.Header.Set("Authorization", "Bearer "+testToken)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if code, body := call(http.MethodGet, "/servers/team/work?local=1"); code != http.StatusOK || !strings.Contains(body, `"T-9"`) {
		t.Errorf("GET team's work = %d %s, want its tickets", code, body)
	}
	if code, _ := call(http.MethodPost, "/servers/team/runs/7/stop"); code != http.StatusOK || len(team.stopped) != 1 || team.stopped[0] != 7 {
		t.Errorf("stop on team = %d, stopped %v; want run 7 stopped there", code, team.stopped)
	}
	if len(own.stopped) != 0 {
		t.Errorf("this server stopped %v, want nothing", own.stopped)
	}
	if code, body := call(http.MethodGet, "/servers/own/servers/team/work?local=1"); code != http.StatusNotFound {
		t.Errorf("a call through this server back to /servers = %d %s, want 404", code, body)
	}
	if code, _ := call(http.MethodPost, "/servers/own/runs/3/stop"); code != http.StatusOK || len(own.stopped) != 1 || own.stopped[0] != 3 {
		t.Errorf("stop on own = %d, stopped here %v; want run 3 stopped on this server", code, own.stopped)
	}
	if code, _ := call(http.MethodGet, "/servers/nobody/work"); code != http.StatusNotFound {
		t.Errorf("unknown server = %d, want 404", code)
	}
	if code, body := call(http.MethodGet, "/servers/broken/work"); code != http.StatusBadGateway || !strings.Contains(body, "no token file") {
		t.Errorf("broken server = %d %s, want 502 with why", code, body)
	}
}

// /servers/<name>/<path> sends only calls the API routes serve: the
// sign-in routes and the page sit in front of the API, and a browser signed
// in here must not reach them on another server with that server's token,
// so it cannot mint a sign-in link there.
func TestServerCallSendsOnlyAPIRoutes(t *testing.T) {
	t.Parallel()
	var reached atomic.Int32
	team := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(team.Close)
	peer, err := NewClient(team.URL, testToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewServer(&workBackend{fakeBackend: &fakeBackend{}}, ServerConfig{Token: testToken, Server: "own", Peers: func(context.Context) []FeedPeer {
		return []FeedPeer{{Name: "team", Client: peer}}
	}})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	for _, c := range []struct{ method, path string }{
		{http.MethodPost, "/servers/team/ui/sign-in-links"},
		{http.MethodGet, "/servers/team/ui/sign-in?code=x"},
		{http.MethodGet, "/servers/team/assets/app.js"},
		{http.MethodGet, "/servers/team/nothing/here"},
		{http.MethodPost, "/servers/own/ui/sign-in-links"},
		{http.MethodPost, "/servers/team/runs%2F..%2Fui%2Fsign-in-links"},
	} {
		req, _ := http.NewRequestWithContext(t.Context(), c.method, ts.URL+c.path, strings.NewReader(`{"by":"anyone"}`))
		req.Header.Set("Authorization", "Bearer "+testToken)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s %s = %d, want 404", c.method, c.path, resp.StatusCode)
		}
	}
	if n := reached.Load(); n != 0 {
		t.Errorf("team was called %d times, want none", n)
	}
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, ts.URL+"/servers/team/runs/7/stop", nil)
	req.Header.Set("Authorization", "Bearer "+testToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if n := reached.Load(); resp.StatusCode != http.StatusOK || n != 1 {
		t.Errorf("an API call to team = %d, reached %d; want it sent", resp.StatusCode, n)
	}
}

// The step a ticket spent longest in is its slowest; none with no time.
func TestSlowestStep(t *testing.T) {
	t.Parallel()
	cases := []struct {
		steps []WorkStep
		want  string
	}{
		{nil, ""},
		{[]WorkStep{{Step: "plan", Seconds: 0}}, ""},
		{[]WorkStep{{Step: "plan", Seconds: 60}, {Step: "build", Seconds: 600}, {Step: "ci", Seconds: 600}}, "build"},
		{[]WorkStep{{Step: "build", Seconds: 5}, {Step: "approval", Seconds: int64(time.Hour.Seconds())}}, "approval"},
	}
	for _, c := range cases {
		if got := SlowestStep(c.steps); got != c.want {
			t.Errorf("SlowestStep(%v) = %q, want %q", c.steps, got, c.want)
		}
	}
}
