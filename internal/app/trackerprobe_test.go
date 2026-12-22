package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// backlogTracker holds a large ready backlog whose full listing is slower
// than any connection check may wait, and counts what it is asked.
type backlogTracker struct {
	mu         sync.Mutex
	tickets    int
	listings   int
	statusAsks []string
	statusErr  error
}

func (t *backlogTracker) ListReady(ctx context.Context, _ tracker.Query) (tracker.ReadySet, error) {
	t.mu.Lock()
	t.listings++
	t.mu.Unlock()
	<-ctx.Done()
	return tracker.ReadySet{}, fmt.Errorf("list %d tickets: %w", t.tickets, ctx.Err())
}

func (t *backlogTracker) Statuses(_ context.Context, team string) ([]string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.statusAsks = append(t.statusAsks, team)
	if t.statusErr != nil {
		return nil, t.statusErr
	}
	return []string{"To Do", "In Progress", "Done"}, nil
}

// trackerConn checks the connections with the real tracker check against
// tr, every other connection faked up, and returns the tracker's.
func trackerConn(t *testing.T, kind string, tr *backlogTracker) api.Connection {
	t.Helper()
	f := newBackendFixture(t)
	f.b.cfg.Pack.Tracker.Kind, f.b.cfg.Pack.Tracker.Team = kind, "ACME"
	f.b.cfg.Pack.Tracker.Repo = ""
	f.b.cfg.Ready = func(pack.Pack) (readyLister, error) { return tr, nil }
	pr := (&fakeProbes{}).probes()
	pr.Tracker = nil
	f.b.cfg.Probes = pr
	got, err := f.b.Connections(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range got {
		if c.Name == "tracker" {
			return c
		}
	}
	t.Fatalf("connections = %+v; want a tracker", got)
	return api.Connection{}
}

// The tracker's check is one cheap call, whatever the backlog: it lists
// none of the ready tickets, so a backlog slower to list than the check may
// wait still shows the tracker up.
func TestTrackerCheckListsNoTicketsWhateverTheBacklog(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{pack.KindLinear, pack.KindCommand} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			tr := &backlogTracker{tickets: 500}
			c := trackerConn(t, kind, tr)
			if c.State != api.ConnUp {
				t.Errorf("tracker = %+v; want up, as it answers", c)
			}
			if tr.listings != 0 {
				t.Errorf("the check listed the ready tickets %d times; want none", tr.listings)
			}
			if len(tr.statusAsks) != 1 || tr.statusAsks[0] != "ACME" {
				t.Errorf("statuses asked for %v; want once, for the pack's team ACME", tr.statusAsks)
			}
		})
	}
}

// pingTracker is a backlog whose statuses are its own settings, so it is
// checked by its Ping.
type pingTracker struct {
	backlogTracker
	pings   int
	pingErr error
}

func (t *pingTracker) Ping(context.Context) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pings++
	return t.pingErr
}

// A tracker that can be pinged, as GitHub's, is checked by that one call,
// neither listing its tickets nor reading statuses it holds itself.
func TestTrackerCheckPingsATrackerThatCan(t *testing.T) {
	t.Parallel()
	for _, pingErr := range []error{nil, errors.New("repository not found")} {
		tr := &pingTracker{backlogTracker: backlogTracker{tickets: 500}, pingErr: pingErr}
		f := newBackendFixture(t)
		f.b.cfg.Pack.Tracker.Kind, f.b.cfg.Pack.Tracker.Repo = pack.KindGitHub, "acme/api"
		f.b.cfg.Ready = func(pack.Pack) (readyLister, error) { return tr, nil }
		pr := (&fakeProbes{}).probes()
		pr.Tracker = nil
		f.b.cfg.Probes = pr
		got, err := f.b.Connections(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if c := got[0]; c.Name != "tracker" || (c.State == api.ConnUp) != (pingErr == nil) ||
			(pingErr != nil && !strings.Contains(c.Detail, pingErr.Error())) {
			t.Errorf("ping error %v: tracker = %+v", pingErr, c)
		}
		if tr.pings != 1 || tr.listings != 0 || len(tr.statusAsks) != 0 {
			t.Errorf("pings %d, listings %d, status asks %v; want one ping only", tr.pings, tr.listings, tr.statusAsks)
		}
	}
}

// listOnly is a tracker that can only list its ready tickets.
type listOnly struct{}

func (listOnly) ListReady(context.Context, tracker.Query) (tracker.ReadySet, error) {
	return tracker.ReadySet{}, errors.New("listed")
}

// A tracker with no cheap call is down, saying so, rather than listed.
func TestTrackerCheckRefusesATrackerWithNoCheapCall(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	f.b.cfg.Pack.Tracker.Kind = pack.KindCommand
	f.b.cfg.Ready = func(pack.Pack) (readyLister, error) { return listOnly{}, nil }
	pr := (&fakeProbes{}).probes()
	pr.Tracker = nil
	f.b.cfg.Probes = pr
	got, err := f.b.Connections(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if c := got[0]; c.State != api.ConnDown || !strings.Contains(c.Detail, "no cheap call") {
		t.Errorf("tracker = %+v; want down, saying it has no cheap call", c)
	}
}

// A tracker that does not answer is still down, naming its error.
func TestTrackerCheckNamesATrackerThatDoesNotAnswer(t *testing.T) {
	t.Parallel()
	tr := &backlogTracker{statusErr: errors.New("connection refused")}
	c := trackerConn(t, pack.KindCommand, tr)
	if c.State != api.ConnDown || !strings.Contains(c.Detail, "connection refused") || c.Fix == "" {
		t.Errorf("tracker = %+v; want down, naming connection refused, with a fix", c)
	}
}
