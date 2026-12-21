package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// fakePresence is a conductor watching ann-mbp, which holds lease L1 and
// once held L0; eve was declined.
type fakePresence struct {
	mu   sync.Mutex
	got  []string
	away []workerproto.GoingAway
	test []workerproto.SelfTest
}

func (f *fakePresence) known(name string) error {
	switch name {
	case "ann-mbp":
		return nil
	case "eve":
		return fmt.Errorf("%w: eve is declined", ErrConflict)
	}
	return fmt.Errorf("machine %s: %w", name, store.ErrNotFound)
}

func (f *fakePresence) CheckIn(_ context.Context, hb workerproto.Heartbeat) (workerproto.CheckInAnswer, error) {
	if err := f.known(hb.Machine); err != nil {
		return workerproto.CheckInAnswer{}, err
	}
	f.mu.Lock()
	f.got = append(f.got, hb.Machine)
	f.mu.Unlock()
	return workerproto.CheckInAnswer{Machine: hb.Machine, Drop: []workerproto.LeaseRevoked{{Lease: "L0", Ticket: "DEV-1", Why: "taken back"}}}, nil
}

func (f *fakePresence) Away(_ context.Context, g workerproto.GoingAway) error {
	if err := f.known(g.Machine); err != nil {
		return err
	}
	f.mu.Lock()
	f.away = append(f.away, g)
	f.mu.Unlock()
	return nil
}

func (f *fakePresence) SelfTest(_ context.Context, st workerproto.SelfTest) error {
	if err := f.known(st.Machine); err != nil {
		return err
	}
	f.mu.Lock()
	f.test = append(f.test, st)
	f.mu.Unlock()
	return nil
}

// Publish lets ann-mbp publish for L1 alone: L0 was taken back.
func (f *fakePresence) Publish(_ context.Context, p workerproto.Publish) error {
	if err := f.known(p.Machine); err != nil {
		return err
	}
	if p.Lease != "L1" {
		return fmt.Errorf("%w: lease %s was taken back", ErrConflict, p.Lease)
	}
	return nil
}

var annSince = time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)

func (f *fakePresence) Presence(context.Context) ([]MachinePresence, error) {
	return []MachinePresence{{Machine: "ann-mbp", State: "offline", Since: annSince, LastSeen: annSince.Add(-2 * time.Minute),
		Why: "no check-in for 2m1s", Work: []MovedWork{{Ticket: "DEV-1", Run: 3, To: "conductor"}}}}, nil
}

func newPresenceServer(t *testing.T, p WorkerPresence) *httptest.Server {
	t.Helper()
	s, err := NewServer(&fakeBackend{}, ServerConfig{Token: testToken, Poll: 5 * time.Millisecond, Presence: p})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return ts
}

func envelope(t *testing.T, m workerproto.Message) string {
	t.Helper()
	b, err := workerproto.Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A check-in is answered with what the machine must drop, as a protocol
// message.
func TestAHeartbeatIsAnsweredWithTheLeasesToDrop(t *testing.T) {
	t.Parallel()
	ts := newPresenceServer(t, &fakePresence{})
	got := call(t, ts, "POST", "/workers/ann-mbp/heartbeat", envelope(t, &workerproto.Heartbeat{Machine: "ann-mbp", Leases: []string{"L0"}}))
	if got.code != http.StatusOK {
		t.Fatalf("status %d: %s", got.code, got.body)
	}
	m, err := workerproto.Decode([]byte(got.body))
	if err != nil {
		t.Fatal(err)
	}
	ans, ok := m.(*workerproto.CheckInAnswer)
	if !ok || len(ans.Drop) != 1 || ans.Drop[0].Lease != "L0" {
		t.Errorf("answer = %+v; want L0 to drop", m)
	}
}

// Going away and a self-test are kept, 204.
func TestGoingAwayAndASelfTestAreKept(t *testing.T) {
	t.Parallel()
	p := &fakePresence{}
	ts := newPresenceServer(t, p)
	if got := call(t, ts, "POST", "/workers/ann-mbp/away", envelope(t, &workerproto.GoingAway{Machine: "ann-mbp", Why: "sleep"})); got.code != http.StatusNoContent {
		t.Errorf("away: %d %s", got.code, got.body)
	}
	st := &workerproto.SelfTest{Machine: "ann-mbp", Checks: []workerproto.Check{{Name: "docker", OK: true}}}
	if got := call(t, ts, "POST", "/workers/ann-mbp/selftest", envelope(t, st)); got.code != http.StatusNoContent {
		t.Errorf("selftest: %d %s", got.code, got.body)
	}
	if len(p.away) != 1 || p.away[0].Why != "sleep" || len(p.test) != 1 {
		t.Errorf("kept away %+v, self-tests %+v; want one of each", p.away, p.test)
	}
}

// What cannot be read, names another machine or is the wrong kind is 400;
// an unknown machine 404; one that may not check in 409.
func TestPresenceRoutesRefuse(t *testing.T) {
	t.Parallel()
	ts := newPresenceServer(t, &fakePresence{})
	hb := func(name string) string { return envelope(t, &workerproto.Heartbeat{Machine: name}) }
	for _, c := range []struct {
		path, body string
		want       int
	}{
		{"/workers/ann-mbp/heartbeat", `{"kind":"heartbeat","version":1,"body":{"machine":"ann-mbp","x":1}}`, http.StatusBadRequest},
		{"/workers/ann-mbp/heartbeat", hb("bob-mini"), http.StatusBadRequest},
		{"/workers/ann-mbp/heartbeat", envelope(t, &workerproto.GoingAway{Machine: "ann-mbp"}), http.StatusBadRequest},
		{"/workers/ann-mbp/away", hb("ann-mbp"), http.StatusBadRequest},
		{"/workers/nobody/heartbeat", hb("nobody"), http.StatusNotFound},
		{"/workers/eve/heartbeat", hb("eve"), http.StatusConflict},
		{"/workers/eve/away", envelope(t, &workerproto.GoingAway{Machine: "eve"}), http.StatusConflict},
	} {
		if got := call(t, ts, "POST", c.path, c.body); got.code != c.want {
			t.Errorf("POST %s %s = %d %s; want %d", c.path, c.body, got.code, got.body, c.want)
		}
	}
}

// A machine may publish for a lease it holds, 204, and not for one taken
// back from it, 409.
func TestPublishingIsAllowedOnlyForALeaseHeld(t *testing.T) {
	t.Parallel()
	ts := newPresenceServer(t, &fakePresence{})
	pub := func(lease string) string {
		return envelope(t, &workerproto.Publish{Machine: "ann-mbp", Lease: lease, What: workerproto.PublishBranch})
	}
	if got := call(t, ts, "POST", "/workers/ann-mbp/publish", pub("L1")); got.code != http.StatusNoContent {
		t.Errorf("publish L1 = %d %s; want 204", got.code, got.body)
	}
	if got := call(t, ts, "POST", "/workers/ann-mbp/publish", pub("L0")); got.code != http.StatusConflict || !strings.Contains(got.body, "taken back") {
		t.Errorf("publish L0 = %d %s; want 409 saying it was taken back", got.code, got.body)
	}
	if got := call(t, ts, "POST", "/workers/ann-mbp/publish", envelope(t, &workerproto.Heartbeat{Machine: "ann-mbp"})); got.code != http.StatusBadRequest {
		t.Errorf("publish with a heartbeat = %d; want 400", got.code)
	}
}

// The presence list shows each machine's state, since when and what
// happened to its work.
func TestThePresenceListShowsSinceWhenAndTheWorkMoved(t *testing.T) {
	t.Parallel()
	ts := newPresenceServer(t, &fakePresence{})
	got := call(t, ts, "GET", "/workers/presence", "")
	if got.code != http.StatusOK {
		t.Fatalf("status %d: %s", got.code, got.body)
	}
	var ps []MachinePresence
	if err := json.Unmarshal([]byte(got.body), &ps); err != nil {
		t.Fatal(err)
	}
	if len(ps) != 1 || !ps[0].Since.Equal(annSince) || len(ps[0].Work) != 1 || ps[0].Work[0].To != "conductor" {
		t.Errorf("presence = %+v; want ann-mbp offline since %s with DEV-1 moved to the conductor", ps, annSince)
	}
}

// A machine's notice is named by its kind and machine, one per machine.
func TestFeedIDNamesAMachineNotice(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		it   InboxItem
		want string
	}{
		{InboxItem{Kind: InboxMachineOffline, Subject: "ann-mbp", Text: "ann-mbp is offline"}, "machine_offline:ann-mbp"},
		{InboxItem{Kind: InboxMachinePaused, Subject: "ann-mbp", Text: "ann-mbp is paused"}, "machine_paused:ann-mbp"},
	} {
		if got := FeedID(tc.it); got != tc.want {
			t.Errorf("FeedID(%+v) = %q, want %q", tc.it, got, tc.want)
		}
	}
}

// Without a watch the routes say which part builds them, and the list is
// empty.
func TestPresenceRoutesWithoutAWatch(t *testing.T) {
	t.Parallel()
	ts := newPresenceServer(t, nil)
	if got := call(t, ts, "POST", "/workers/ann-mbp/heartbeat", ""); got.code != http.StatusNotImplemented {
		t.Errorf("heartbeat without a watch = %d; want 501", got.code)
	}
	if got := call(t, ts, "POST", "/workers/ann-mbp/publish", ""); got.code != http.StatusNotImplemented {
		t.Errorf("publish without a watch = %d; want 501", got.code)
	}
	if got := call(t, ts, "GET", "/workers/presence", ""); got.code != http.StatusOK || strings.TrimSpace(got.body) != "[]" {
		t.Errorf("presence without a watch = %d %s; want 200 []", got.code, got.body)
	}
}
