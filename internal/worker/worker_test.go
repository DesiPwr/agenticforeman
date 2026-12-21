package worker

import (
	"cmp"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

type token string

func (t token) Authorization(context.Context) (string, error) { return "Bearer " + string(t), nil }

type noCred struct{}

func (noCred) Authorization(context.Context) (string, error) { return "", errors.New("no token file") }

// fakeConductor hands out grants once each, then no work, and records
// every message a worker sends it by path.
type fakeConductor struct {
	mu     sync.Mutex
	grants []*workerproto.WorkGrant
	got    map[string][]workerproto.Message
	status int // when set, every answer has this status
	// leaseEvents is what a lease's events read answers, "[]" when empty.
	leaseEvents string
}

func (c *fakeConductor) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.status != 0 {
		http.Error(w, `{"error":"no"}`, c.status)
		return
	}
	if r.Method == http.MethodGet { // a lease's events
		_, _ = w.Write([]byte(cmp.Or(c.leaseEvents, "[]")))
		return
	}
	m, err := workerproto.Decode(body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if c.got == nil {
		c.got = map[string][]workerproto.Message{}
	}
	c.got[r.URL.Path] = append(c.got[r.URL.Path], m)
	if strings.HasSuffix(r.URL.Path, "/checks/admit") { // the check queue has room
		out, _ := workerproto.Encode(&workerproto.CheckAdmitAnswer{Admitted: true})
		_, _ = w.Write(out)
		return
	}
	if !strings.HasSuffix(r.URL.Path, "/work") || len(c.grants) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	g := c.grants[0]
	c.grants = c.grants[1:]
	out, _ := workerproto.Encode(g)
	_, _ = w.Write(out)
}

func (c *fakeConductor) sent(path string) []workerproto.Message {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.got[path]
}

// noAgents is a runtime no test here reaches.
type noAgents struct{}

func (noAgents) Name() string                       { return "none" }
func (noAgents) Capabilities() []runtime.Capability { return nil }
func (noAgents) Start(context.Context, runtime.Request) (runtime.Result, error) {
	return runtime.Result{}, errors.New("no agents here")
}
func (noAgents) Resume(context.Context, runtime.Request) (runtime.Result, error) {
	return runtime.Result{}, errors.New("no agents here")
}

func hubCmd(string, string) (string, []string, map[string]string) { return "afm", []string{"hub"}, nil }

var hooks = Hooks{Command: func(g workerproto.WorkGrant, role, event, root string) string {
	return "afm hook " + event + " --lease " + g.Lease + " --role " + role + " --ticket " + g.Ticket.Key + " --root " + root
}}

func TestClientSaysWhatTheConductorRefused(t *testing.T) {
	for status, want := range map[int]error{http.StatusUnauthorized: ErrRefused, http.StatusForbidden: ErrRefused,
		http.StatusNotFound: ErrRefused, http.StatusConflict: ErrLease, http.StatusInternalServerError: nil} {
		srv := httptest.NewServer(&fakeConductor{status: status})
		c := NewClient(srv.URL+"/", "ann", token("t"), nil)
		err := c.Push(context.Background(), &workerproto.PushRequest{Lease: "L1", Ticket: "DEV-7", Branch: "b"})
		switch {
		case err == nil:
			t.Errorf("%d: no error", status)
		case want != nil && !errors.Is(err, want):
			t.Errorf("%d: %v; want %v", status, err, want)
		case want == nil && (errors.Is(err, ErrRefused) || errors.Is(err, ErrLease)):
			t.Errorf("%d: %v; want neither refusal", status, err)
		case !strings.Contains(err.Error(), "no"):
			t.Errorf("%d: %v; want the conductor's reason", status, err)
		}
		srv.Close()
	}
	if err := NewClient("http://127.0.0.1:1", "ann", noCred{}, nil).Result(context.Background(), &workerproto.Result{}); err == nil ||
		!strings.Contains(err.Error(), "credential") {
		t.Errorf("no credential: %v; want it said", err)
	}
	if c := NewClient("http://x", "ann", token("t"), nil); c.Machine() != "ann" {
		t.Errorf("Machine() = %q", c.Machine())
	}
}

func TestRunNeedsItsParts(t *testing.T) {
	c := NewClient("http://x", "ann", token("t"), nil)
	for name, cfg := range map[string]Config{
		"no machine": {Conductor: "http://x", Client: c, Runtime: noAgents{}, Hub: hubCmd, Hooks: hooks, Home: "h"},
		"no client":  {Machine: "ann", Conductor: "http://x", Runtime: noAgents{}, Hub: hubCmd, Hooks: hooks, Home: "h"},
		"no runtime": {Machine: "ann", Conductor: "http://x", Client: c, Hub: hubCmd, Hooks: hooks, Home: "h"},
		"no home":    {Machine: "ann", Conductor: "http://x", Client: c, Runtime: noAgents{}, Hub: hubCmd, Hooks: hooks},
		"no hooks":   {Machine: "ann", Conductor: "http://x", Client: c, Runtime: noAgents{}, Hub: hubCmd, Home: "h"},
	} {
		if err := Run(context.Background(), cfg); err == nil {
			t.Errorf("%s: Run started", name)
		}
	}
}

// The loop asks only while every MayAsk allows it, with what Enrich adds,
// and starts and stops its background tasks with it.
func TestRunAsksOnlyWhenItMay(t *testing.T) {
	fake := &fakeConductor{}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	var mu sync.Mutex
	may := false
	bg := &background{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Config{Machine: "ann", Conductor: srv.URL, Client: NewClient(srv.URL, "ann", token("t"), nil),
			Home: t.TempDir(), Slots: 2, Repos: []string{"acme/web"}, Poll: 5 * time.Millisecond, Runtime: noAgents{}, Hub: hubCmd, Hooks: hooks,
			Background: []Background{bg},
			Enrich:     []func(context.Context, *workerproto.WorkRequest){func(_ context.Context, r *workerproto.WorkRequest) { r.Connectors = append(r.Connectors, "linear") }},
			MayAsk: []func(context.Context) (bool, string){func(context.Context) (bool, string) {
				mu.Lock()
				defer mu.Unlock()
				return may, "the owner is at the keyboard"
			}}})
	}()
	waitFor(t, func() bool { return bg.started() })
	if n := len(fake.sent("/workers/ann/work")); n != 0 {
		t.Fatalf("asked %d times while it might not", n)
	}
	mu.Lock()
	may = true
	mu.Unlock()
	waitFor(t, func() bool { return len(fake.sent("/workers/ann/work")) > 0 })
	r := fake.sent("/workers/ann/work")[0].(*workerproto.WorkRequest)
	if r.Machine != "ann" || r.Slots != 2 || len(r.Connectors) != 1 || len(r.Repos) != 1 {
		t.Errorf("work request %+v; want ann's two free slots, its repo and what Enrich added", r)
	}
	cancel()
	if err := <-done; err != nil {
		t.Errorf("Run: %v", err)
	}
	if !bg.stopped() {
		t.Error("the background task was not stopped with the loop")
	}
}

// A conductor that refuses the machine ends the loop.
func TestRunEndsWhenRefused(t *testing.T) {
	srv := httptest.NewServer(&fakeConductor{status: http.StatusForbidden})
	defer srv.Close()
	err := Run(context.Background(), Config{Machine: "ann", Conductor: srv.URL, Client: NewClient(srv.URL, "ann", token("t"), nil),
		Home: t.TempDir(), Poll: time.Millisecond, Runtime: noAgents{}, Hub: hubCmd, Hooks: hooks})
	if !errors.Is(err, ErrRefused) {
		t.Errorf("Run = %v; want refused", err)
	}
}

// A grant the machine cannot clone ends in a failed result, reported to
// the conductor under its lease, and frees the slot.
func TestAGrantThatCannotStartReportsFailed(t *testing.T) {
	fake := &fakeConductor{grants: []*workerproto.WorkGrant{{Lease: "LEASE1234567", Run: 3, Task: workerproto.TaskBuild,
		Ticket: workerproto.Ticket{Key: "DEV-7"}, Remote: t.TempDir() + "/missing.git",
		Plan: workerproto.PlanPart{Branch: "afm/dev-7", Base: "main"}}}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Config{Machine: "ann", Conductor: srv.URL, Client: NewClient(srv.URL, "ann", token("t"), nil),
			Home: t.TempDir(), Poll: 5 * time.Millisecond, Runtime: noAgents{}, Hub: hubCmd, Hooks: hooks})
	}()
	waitFor(t, func() bool { return len(fake.sent("/workers/ann/results")) > 0 })
	cancel()
	<-done
	res := fake.sent("/workers/ann/results")[0].(*workerproto.Result)
	if res.Lease != "LEASE1234567" || res.Ticket != "DEV-7" || res.Branch != "afm/dev-7" || res.Outcome != workerproto.OutcomeFailed ||
		!strings.Contains(res.Why, "clone") {
		t.Errorf("result %+v; want a failed clone under the lease", res)
	}
}

type background struct {
	mu        sync.Mutex
	on, ended bool
}

func (b *background) Name() string { return "test" }
func (b *background) Start(context.Context, Info) func() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.on = true
	return func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.ended = true
	}
}
func (b *background) started() bool { b.mu.Lock(); defer b.mu.Unlock(); return b.on }
func (b *background) stopped() bool { b.mu.Lock(); defer b.mu.Unlock(); return b.ended }

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("timed out")
}

func TestInboxText(t *testing.T) {
	for answer, want := range map[string]string{
		`{"result":{"content":[{"type":"text","text":"[{\"body\":\"Blue\"}]"}]}}`: `[{"body":"Blue"}]`,
		`{"result":{"content":[{"type":"text","text":"[]"}]}}`:                    "",
		`{"result":{"content":[{"type":"text","text":"no"}],"isError":true}}`:     "",
		`not json`: "",
	} {
		if got := inboxText([]byte(answer)); got != want {
			t.Errorf("inboxText(%s) = %q; want %q", answer, got, want)
		}
	}
}

func TestGateWhy(t *testing.T) {
	for want, out := range map[string]review.Outcome{
		"the review gate did not pass": {},
		"the review gate did not pass: check make test failed; a bug; the review could not run: no block": {
			Failed: []review.CheckResult{{Name: "make test"}}, Findings: []review.Finding{{Summary: "a bug"}}, Incomplete: "no block"},
	} {
		if got := gateWhy(out); got != want {
			t.Errorf("gateWhy = %q; want %q", got, want)
		}
	}
}

// the gate here is given the grant's waivers, and a waived
// finding no longer blocks the ticket; a grant with none gives the gate
// none, as before.
func TestTheGateHereIsGivenTheGrantsWaivers(t *testing.T) {
	if gateWaivers(nil) != nil {
		t.Error("a grant with no waivers gave the gate some")
	}
	read := gateWaivers([]workerproto.Waiver{{File: "ci.yml", Rule: "r", Summary: "CI change", Note: "keep it", By: "naresh", Via: "decision 7"}})
	if read == nil {
		t.Fatal("the grant's waivers did not reach the gate")
	}
	ws := read(context.Background())
	got := review.Waive([]review.Finding{{Severity: review.MustFix, File: "ci.yml", Rule: "r", Summary: "CI change"}}, ws)
	if got[0].Severity != review.ShouldFix || !strings.Contains(got[0].Summary, "keep it") {
		t.Errorf("finding = %+v, want it waived with the note", got[0])
	}
}

func TestBuildPrompt(t *testing.T) {
	p := buildPrompt(workerproto.WorkGrant{Ticket: workerproto.Ticket{Key: "DEV-7", Title: "Show", Criteria: []string{"It shows"}},
		Plan: workerproto.PlanPart{Branch: "afm/dev-7", Base: "main"}})
	for _, want := range []string{"Build DEV-7: Show", "* It shows", "branch afm/dev-7 from main", "afm-report"} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt lacks %q:\n%s", want, p)
		}
	}
	if shortLease("ABCDEFGHIJ") != "ABCDEFGH" || shortLease("AB") != "AB" {
		t.Error("shortLease")
	}
}
