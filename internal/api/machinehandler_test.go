package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// On the worker link a machine checks in, goes away, reports its self-test
// and asks to publish for itself alone: the machine its key proved must be
// the one the path names, and no other route is served. Its build's calls,
// work, events, result, its agents' hub calls and hooks, its pushes and
// reads of its ticket's events, reach the backend that builds on workers,
// the one the API's same routes reach.
func TestTheMachineHandlerServesAMachineItsOwnRoutes(t *testing.T) {
	t.Parallel()
	p := &fakePresence{}
	proved := func(r *http.Request) (string, bool) {
		name := r.Header.Get("X-Proved")
		return name, name != ""
	}
	b := &buildBackend{grant: &workerproto.WorkGrant{Lease: "L1", Ticket: workerproto.Ticket{Key: "DEV-1"}}}
	ts := httptest.NewServer(MachineHandler(p, b, proved, nil))
	t.Cleanup(ts.Close)
	send := func(method, path, as, body string) int {
		req, err := http.NewRequestWithContext(t.Context(), method, ts.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if as != "" {
			req.Header.Set("X-Proved", as)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		return res.StatusCode
	}
	hb := envelope(t, &workerproto.Heartbeat{Machine: "ann-mbp"})
	for _, c := range []struct {
		method, path, as, body string
		want                   int
	}{
		{"POST", "/workers/ann-mbp/heartbeat", "ann-mbp", hb, http.StatusOK},
		{"POST", "/workers/ann-mbp/away", "ann-mbp", envelope(t, &workerproto.GoingAway{Machine: "ann-mbp"}), http.StatusNoContent},
		{"POST", "/workers/ann-mbp/selftest", "ann-mbp", envelope(t, &workerproto.SelfTest{Machine: "ann-mbp"}), http.StatusNoContent},
		{"POST", "/workers/ann-mbp/publish", "ann-mbp", envelope(t, &workerproto.Publish{Machine: "ann-mbp", Lease: "L1"}), http.StatusNoContent},
		{"POST", "/workers/ann-mbp/work", "ann-mbp", envelope(t, &workerproto.WorkRequest{Machine: "ann-mbp", Slots: 1}), http.StatusOK},
		{"POST", "/workers/ann-mbp/events", "ann-mbp", envelope(t, &workerproto.EventReport{Lease: "L1", Event: "worker_started"}), http.StatusNoContent},
		{"POST", "/workers/ann-mbp/results", "ann-mbp", envelope(t, &workerproto.Result{Lease: "L1", Outcome: workerproto.OutcomeDone}), http.StatusNoContent},
		{"POST", "/workers/ann-mbp/hub", "ann-mbp", envelope(t, &workerproto.HubCall{Lease: "L1", Role: "builder", Line: `{"jsonrpc":"2.0","id":1,"method":"ping"}`}), http.StatusOK},
		{"POST", "/workers/ann-mbp/hook", "ann-mbp", envelope(t, &workerproto.HookCall{Lease: "L1", Role: "builder", Event: "stop", Input: "{}"}), http.StatusNoContent},
		{"POST", "/workers/ann-mbp/push", "ann-mbp", envelope(t, &workerproto.PushRequest{Lease: "L1", Branch: "afm/dev-1"}), http.StatusNoContent},
		{"GET", "/workers/ann-mbp/leases/L1/events?after=0", "ann-mbp", "", http.StatusOK},
		{"POST", "/workers/ann-mbp/results", "bob-mini", envelope(t, &workerproto.Result{Lease: "L1"}), http.StatusForbidden},
		{"POST", "/workers/ann-mbp/hub", "bob-mini", envelope(t, &workerproto.HubCall{Lease: "L1", Role: "builder"}), http.StatusForbidden},
		{"POST", "/workers/ann-mbp/heartbeat", "bob-mini", hb, http.StatusForbidden},
		{"POST", "/workers/ann-mbp/heartbeat", "", hb, http.StatusForbidden},
		{"POST", "/workers/ann-mbp/approve", "ann-mbp", "{}", http.StatusNotFound},
	} {
		if got := send(c.method, c.path, c.as, c.body); got != c.want {
			t.Errorf("%s %s as %q = %d; want %d", c.method, c.path, c.as, got, c.want)
		}
	}
	if len(p.got) != 1 || len(p.away) != 1 {
		t.Errorf("the watch heard check-ins %v and going away %v; want one of each", p.got, p.away)
	}
	want := []string{"work ann-mbp ", "event ann-mbp worker_started", "result ann-mbp done", "hub ann-mbp", "hook ann-mbp stop",
		"push ann-mbp afm/dev-1", "events ann-mbp L1 0"}
	if strings.Join(b.calls, "|") != strings.Join(want, "|") {
		t.Errorf("the builds heard %q; want %q", b.calls, want)
	}
}

// Without builds the link serves a machine's presence alone.
func TestTheMachineHandlerWithoutBuildsServesNoBuildRoute(t *testing.T) {
	t.Parallel()
	proved := func(*http.Request) (string, bool) { return "ann-mbp", true }
	ts := httptest.NewServer(MachineHandler(&fakePresence{}, nil, proved, nil))
	t.Cleanup(ts.Close)
	body := envelope(t, &workerproto.WorkRequest{Machine: "ann-mbp", Slots: 1})
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, ts.URL+"/workers/ann-mbp/work", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Errorf("work without builds = %d; want 404", res.StatusCode)
	}
}
