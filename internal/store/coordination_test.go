package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func saveSurfaces(t *testing.T, s *Store, runID int64, names ...string) {
	t.Helper()
	for _, n := range names {
		if err := s.SaveSurface(context.Background(), Surface{RunID: runID, Name: n, Paths: []string{n + "/"}}); err != nil {
			t.Fatalf("SaveSurface(%s): %v", n, err)
		}
	}
}

func TestLinkTicketSurfaceRefusesBadEdges(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	saveSurfaces(t, s, run.ID, "api")
	if err := s.LinkTicketSurface(ctx, TicketSurface{RunID: run.ID, TicketKey: "DEV-4", Surface: "api", Relation: "eats"}); err == nil {
		t.Error("LinkTicketSurface with an unknown relation succeeded, want an error")
	}
	if err := s.LinkTicketSurface(ctx, TicketSurface{RunID: run.ID, TicketKey: "DEV-4", Surface: "nowhere", Relation: RelConsumes}); err == nil {
		t.Error("LinkTicketSurface to a surface the run lacks succeeded, want an error")
	}
}

// A ticket moved to another repo before approval loses its old edges; the
// others keep theirs.
func TestUnlinkTicketSurfacesForgetsOneTicketsEdges(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	saveSurfaces(t, s, run.ID, "api")
	for _, ts := range []TicketSurface{
		{RunID: run.ID, TicketKey: "DEV-4", Surface: "api", Relation: RelProduces},
		{RunID: run.ID, TicketKey: "DEV-5", Surface: "api", Relation: RelConsumes},
	} {
		if err := s.LinkTicketSurface(ctx, ts); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.UnlinkTicketSurfaces(ctx, run.ID, "DEV-5"); err != nil {
		t.Fatalf("UnlinkTicketSurfaces: %v", err)
	}
	if got, err := s.ConsumersOf(ctx, run.ID, "api"); err != nil || len(got) != 0 {
		t.Errorf("consumers of api = %v, %v; want none", got, err)
	}
	if got, err := s.ProducersOf(ctx, run.ID, "api"); err != nil || !slices.Equal(got, []string{"DEV-4"}) {
		t.Errorf("producers of api = %v, %v; want DEV-4 kept", got, err)
	}
}

func TestTicketSurfacesAndReadiness(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	saveSurfaces(t, s, run.ID, "api", "types")

	for _, ts := range []TicketSurface{
		{RunID: run.ID, TicketKey: "DEV-1", Surface: "api", Relation: RelProduces},
		{RunID: run.ID, TicketKey: "DEV-4", Surface: "types", Relation: RelProduces},
		{RunID: run.ID, TicketKey: "DEV-2", Surface: "api", Relation: RelConsumes},
		{RunID: run.ID, TicketKey: "DEV-2", Surface: "types", Relation: RelConsumes},
		{RunID: run.ID, TicketKey: "DEV-3", Surface: "api", Relation: RelConsumes},
		{RunID: run.ID, TicketKey: "DEV-3", Surface: "api", Relation: RelConsumes}, // twice is once
	} {
		if err := s.LinkTicketSurface(ctx, ts); err != nil {
			t.Fatalf("LinkTicketSurface(%+v): %v", ts, err)
		}
	}
	consumers, err := s.ConsumersOf(ctx, run.ID, "api")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(consumers, []string{"DEV-2", "DEV-3"}) {
		t.Errorf("ConsumersOf(api) = %v, want DEV-2 and DEV-3", consumers)
	}

	unfrozen := func(ticket string) []string {
		t.Helper()
		got, err := s.UnfrozenConsumed(ctx, run.ID, ticket)
		if err != nil {
			t.Fatalf("UnfrozenConsumed(%s): %v", ticket, err)
		}
		return got
	}
	if got := unfrozen("DEV-2"); !slices.Equal(got, []string{"api", "types"}) {
		t.Errorf("DEV-2 waits on %v, want api and types", got)
	}
	if got := unfrozen("DEV-1"); len(got) != 0 {
		t.Errorf("producer DEV-1 waits on %v, want nothing: producers write the contract", got)
	}

	// A proposed contract is not enough; a frozen one is.
	if _, err := s.ProposeContract(ctx, run.ID, "api", "builder-DEV-1", "v1"); err != nil {
		t.Fatal(err)
	}
	if got := unfrozen("DEV-3"); !slices.Equal(got, []string{"api"}) {
		t.Errorf("DEV-3 with api only proposed waits on %v, want api", got)
	}
	if err := s.FreezeContract(ctx, run.ID, "api", 1); err != nil {
		t.Fatal(err)
	}
	if got := unfrozen("DEV-3"); len(got) != 0 {
		t.Errorf("DEV-3 with api frozen waits on %v, want nothing", got)
	}
	if got := unfrozen("DEV-2"); !slices.Equal(got, []string{"types"}) {
		t.Errorf("DEV-2 waits on %v, want types only", got)
	}
}

func frozenOf(t *testing.T, s *Store, runID int64, surface string) int {
	t.Helper()
	cv, err := s.FrozenContract(context.Background(), runID, surface)
	if err != nil {
		t.Fatal(err)
	}
	return cv.Version
}

func openPauses(t *testing.T, s *Store, runID int64, ticket string) []Pause {
	t.Helper()
	ps, err := s.OpenPauses(context.Background(), runID, ticket)
	if err != nil {
		t.Fatal(err)
	}
	return ps
}

func TestFreezeContractPausing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	saveSurfaces(t, s, run.ID, "api")
	for _, body := range []string{"v1", "v2", "v3"} {
		if _, err := s.ProposeContract(ctx, run.ID, "api", "builder-DEV-1", body); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.FreezeContract(ctx, run.ID, "api", 1); err != nil {
		t.Fatal(err)
	}
	send := func(ticket, kind string) PauseSend {
		return PauseSend{
			Pause:   Pause{RunID: run.ID, TicketKey: ticket, Surface: "api", FromVersion: 1, ToVersion: 2},
			Message: Message{RunID: run.ID, From: "architect", To: "builder-" + ticket, Kind: kind, Body: "api changed"},
			Event:   Event{RunID: run.ID, Kind: "contract_paused", Subject: ticket, Body: "{}"},
		}
	}
	frozen := func() int { return frozenOf(t, s, run.ID, "api") }
	open := func(ticket string) int { return len(openPauses(t, s, run.ID, ticket)) }

	// The second pause is bad, so the first, its event and the freeze are
	// undone too.
	_, err := s.FreezeContractPausing(ctx, run.ID, "api", 2, 1, []PauseSend{send("DEV-2", KindBlocking), send("DEV-3", KindInfo)})
	if err == nil {
		t.Fatal("a freeze with a bad pause succeeded, want an error")
	}
	if v, n := frozen(), open("DEV-2"); v != 1 || n != 0 {
		t.Errorf("after a failed freeze: v%d frozen and DEV-2 has %d pauses, want v1 and none", v, n)
	}
	assertEvents(t, s, run.ID, "after a failed freeze")
	// Frozen over a version that is not the frozen one, the pauses would
	// name the wrong difference.
	if _, err := s.FreezeContractPausing(ctx, run.ID, "api", 3, 2, nil); !errors.Is(err, ErrStaleFreeze) {
		t.Errorf("freeze over v2 with v1 frozen = %v, want ErrStaleFreeze", err)
	}

	paused, err := s.FreezeContractPausing(ctx, run.ID, "api", 2, 1, []PauseSend{send("DEV-2", KindBlocking), send("DEV-3", KindBlocking)})
	if err != nil {
		t.Fatalf("FreezeContractPausing: %v", err)
	}
	if !slices.Equal(paused, []string{"DEV-2", "DEV-3"}) {
		t.Errorf("FreezeContractPausing paused %v, want DEV-2 and DEV-3", paused)
	}
	if v, n2, n3 := frozen(), open("DEV-2"), open("DEV-3"); v != 2 || n2 != 1 || n3 != 1 {
		t.Errorf("after the freeze: v%d frozen, %d and %d pauses, want v2 and one each", v, n2, n3)
	}
	// Each pause's event is written with it: a reader that sees the pause
	// sees its event, so nothing reacting to the pause can record its own
	// events ahead of it.
	assertEvents(t, s, run.ID, "after the freeze", "contract_paused DEV-2 {}", "contract_paused DEV-3 {}")
}

// assertEvents checks a run's events, oldest first, each as
// "kind subject body".
func assertEvents(t *testing.T, s *Store, runID int64, when string, want ...string) {
	t.Helper()
	evs, err := s.ListEvents(context.Background(), runID, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, e := range evs {
		got = append(got, e.Kind+" "+e.Subject+" "+e.Body)
	}
	if !slices.Equal(got, want) {
		t.Errorf("events %s = %q, want %q", when, got, want)
	}
}

// Older code froze the new version and then sent pauses one by one, so a
// failure left the version frozen with some consumers never paused. Freezing
// the same version again pauses the rest, and only them.
func TestFreezeContractPausingRepairsAHalfPausedVersion(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	saveSurfaces(t, s, run.ID, "api")
	for _, body := range []string{"v1", "v2"} {
		if _, err := s.ProposeContract(ctx, run.ID, "api", "builder-DEV-1", body); err != nil {
			t.Fatal(err)
		}
	}
	send := func(ticket string) PauseSend {
		return PauseSend{
			Pause:   Pause{RunID: run.ID, TicketKey: ticket, Surface: "api", FromVersion: 1, ToVersion: 2},
			Message: Message{RunID: run.ID, From: "architect", To: "builder-" + ticket, Kind: KindBlocking, Body: "api changed"},
			Event:   Event{RunID: run.ID, Kind: "contract_paused", Subject: ticket, Body: "{}"},
		}
	}
	if err := s.FreezeContract(ctx, run.ID, "api", 1); err != nil {
		t.Fatal(err)
	}
	if err := s.FreezeContract(ctx, run.ID, "api", 2); err != nil {
		t.Fatal(err)
	}
	ps := send("DEV-2")
	if _, err := s.SendPause(ctx, ps.Pause, ps.Message); err != nil {
		t.Fatal(err)
	}

	paused, err := s.FreezeContractPausing(ctx, run.ID, "api", 2, 1, []PauseSend{send("DEV-2"), send("DEV-3")})
	if err != nil {
		t.Fatalf("repairing freeze: %v", err)
	}
	if !slices.Equal(paused, []string{"DEV-3"}) {
		t.Errorf("repairing freeze paused %v, want only DEV-3", paused)
	}
	assertEvents(t, s, run.ID, "after the repair", "contract_paused DEV-3 {}")
	if n2, n3 := len(openPauses(t, s, run.ID, "DEV-2")), len(openPauses(t, s, run.ID, "DEV-3")); n2 != 1 || n3 != 1 {
		t.Errorf("after the repair DEV-2 has %d pauses and DEV-3 %d, want one each", n2, n3)
	}
	if v := frozenOf(t, s, run.ID, "api"); v != 2 {
		t.Errorf("frozen after the repair = v%d, want v2", v)
	}
	// Run again, everyone is paused already, so it pauses no one twice.
	paused, err = s.FreezeContractPausing(ctx, run.ID, "api", 2, 1, []PauseSend{send("DEV-2"), send("DEV-3")})
	if err != nil || len(paused) != 0 {
		t.Errorf("repeated freeze = %v, %v, want nobody paused and no error", paused, err)
	}
	if n := len(openPauses(t, s, run.ID, "DEV-3")); n != 1 {
		t.Errorf("DEV-3 has %d pauses after a repeated freeze, want 1", n)
	}
	// A from no older than version is not a change.
	if _, err := s.FreezeContractPausing(ctx, run.ID, "api", 2, 2, nil); !errors.Is(err, ErrStaleFreeze) {
		t.Errorf("freeze v2 over v2 = %v, want ErrStaleFreeze", err)
	}
}

func TestPreviousFrozen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	saveSurfaces(t, s, run.ID, "api")
	for _, body := range []string{"v1", "v2", "v3"} {
		if _, err := s.ProposeContract(ctx, run.ID, "api", "builder-DEV-1", body); err != nil {
			t.Fatal(err)
		}
	}
	for _, v := range []int{1, 3} {
		if err := s.FreezeContract(ctx, run.ID, "api", v); err != nil {
			t.Fatal(err)
		}
	}
	cv, err := s.PreviousFrozen(ctx, run.ID, "api", 3)
	if err != nil || cv.Version != 1 || cv.Body != "v1" {
		t.Errorf("PreviousFrozen(v3) = %+v, %v, want v1: v2 was never frozen", cv, err)
	}
	if _, err := s.PreviousFrozen(ctx, run.ID, "api", 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("PreviousFrozen(v1) = %v, want ErrNotFound", err)
	}
}

func TestSendPauseErrorsNameTheSurfaceVersionAndRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	_, err := s.SendPause(ctx,
		Pause{RunID: run.ID, TicketKey: "DEV-2", Surface: "api", FromVersion: 1, ToVersion: 2},
		Message{RunID: run.ID, From: "afm", To: "builder-DEV-2", Kind: KindBlocking, Body: "api changed"})
	want := fmt.Sprintf("pause DEV-2 for api v2 in run %d", run.ID)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("SendPause on a closed store = %v, want it to say %q", err, want)
	}
}

func TestPauses(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	saveSurfaces(t, s, run.ID, "api")

	p, err := s.SendPause(ctx,
		Pause{RunID: run.ID, TicketKey: "DEV-2", Surface: "api", FromVersion: 1, ToVersion: 2},
		Message{RunID: run.ID, From: "afm", To: "builder-DEV-2", Kind: KindBlocking, Body: "api changed"})
	if err != nil {
		t.Fatalf("SendPause: %v", err)
	}
	if p.MessageID == 0 || p.Body != "api changed" {
		t.Errorf("SendPause = %+v, want its message id and body", p)
	}
	if _, err := s.SendPause(ctx, Pause{RunID: run.ID, TicketKey: "DEV-2", Surface: "api"},
		Message{RunID: run.ID, From: "afm", To: "x", Kind: KindInfo, Body: "y"}); err == nil {
		t.Error("SendPause with an info message succeeded, want an error: a pause holds until it is acknowledged")
	}

	open, err := s.OpenPauses(ctx, run.ID, "DEV-2")
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 1 || open[0] != p {
		t.Fatalf("OpenPauses = %+v, want only %+v", open, p)
	}
	if other, _ := s.OpenPauses(ctx, run.ID, "DEV-3"); len(other) != 0 {
		t.Errorf("OpenPauses(DEV-3) = %+v, want none", other)
	}
	inbox, _ := s.Inbox(ctx, run.ID, "builder-DEV-2")
	if len(inbox) != 1 || inbox[0].ID != p.MessageID {
		t.Errorf("Inbox = %+v, want the pause's message", inbox)
	}
	// Acknowledging the message lifts the pause.
	if err := s.MarkRead(ctx, run.ID, p.MessageID); err != nil {
		t.Fatal(err)
	}
	if open, _ = s.OpenPauses(ctx, run.ID, "DEV-2"); len(open) != 0 {
		t.Errorf("OpenPauses after the ack = %+v, want none", open)
	}
}

func grantedLease(t *testing.T, s *Store, runID int64, surface, ticket string) Lease {
	t.Helper()
	ctx := context.Background()
	l, err := s.RequestLease(ctx, Lease{RunID: runID, Surface: surface, TicketKey: ticket})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetLeaseState(ctx, runID, l.ID, LeaseGranted, "ok"); err != nil {
		t.Fatal(err)
	}
	return l
}

func TestLeaseExpiry(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	saveSurfaces(t, s, run.ID, "api", "types")

	now := fixedNow
	s.now = func() time.Time { return now }
	idle := grantedLease(t, s, run.ID, "api", "DEV-1")
	busy := grantedLease(t, s, run.ID, "types", "DEV-1")
	asked, _ := s.RequestLease(ctx, Lease{RunID: run.ID, Surface: "api", TicketKey: "DEV-2"})

	// An edit an hour later keeps busy alive; idle has had none.
	now = fixedNow.Add(time.Hour)
	if err := s.TouchLease(ctx, run.ID, busy.ID); err != nil {
		t.Fatalf("TouchLease: %v", err)
	}
	if err := s.TouchLease(ctx, run.ID, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("TouchLease(999) = %v, want ErrNotFound", err)
	}
	now = fixedNow.Add(90 * time.Minute)
	expired, err := s.ExpireIdleLeases(ctx, run.ID, now.Add(-time.Hour))
	if err != nil {
		t.Fatalf("ExpireIdleLeases: %v", err)
	}
	if len(expired) != 1 || expired[0].ID != idle.ID {
		t.Fatalf("expired %+v, want only lease %d", expired, idle.ID)
	}
	states := leaseStates(t, s, run.ID)
	if states[idle.ID] != LeaseReleased || states[busy.ID] != LeaseGranted || states[asked.ID] != LeaseRequested {
		t.Errorf("states = %v, want idle released, busy granted and the request untouched", states)
	}

	n, err := s.ReleaseTicketLeases(ctx, run.ID, "DEV-1", "ticket left building")
	if err != nil {
		t.Fatalf("ReleaseTicketLeases: %v", err)
	}
	if n != 1 {
		t.Errorf("released %d, want 1 (busy)", n)
	}
	if states = leaseStates(t, s, run.ID); states[busy.ID] != LeaseReleased || states[asked.ID] != LeaseRequested {
		t.Errorf("states = %v, want busy released and DEV-2's request untouched", states)
	}
}

// A building ticket can change files from the shell, which no hook sees, so
// its idle leases stay; leases of tickets in any other state still expire.
func TestBuildingTicketLeasesDoNotExpire(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	saveSurfaces(t, s, run.ID, "api", "types", "docs")

	now := fixedNow
	s.now = func() time.Time { return now }
	for key, state := range map[string]string{"DEV-1": "building", "DEV-2": "review"} {
		if err := s.SaveTicket(ctx, Ticket{RunID: run.ID, Key: key, State: state}); err != nil {
			t.Fatal(err)
		}
	}
	building := grantedLease(t, s, run.ID, "api", "DEV-1")
	reviewing := grantedLease(t, s, run.ID, "types", "DEV-2")
	unsaved := grantedLease(t, s, run.ID, "docs", "DEV-3")

	now = fixedNow.Add(4 * time.Hour)
	expired, err := s.ExpireIdleLeases(ctx, run.ID, now.Add(-3*time.Hour))
	if err != nil {
		t.Fatalf("ExpireIdleLeases: %v", err)
	}
	var ids []int64
	for _, l := range expired {
		ids = append(ids, l.ID)
	}
	if want := []int64{reviewing.ID, unsaved.ID}; !slices.Equal(ids, want) {
		t.Errorf("expired %v, want %v (not the building ticket's lease %d)", ids, want, building.ID)
	}
	if got := leaseStates(t, s, run.ID)[building.ID]; got != LeaseGranted {
		t.Errorf("building ticket's lease = %s, want granted", got)
	}

	// Once the ticket leaves building, its idle lease expires like any other.
	if err := s.SaveTicket(ctx, Ticket{RunID: run.ID, Key: "DEV-1", State: "stalled"}); err != nil {
		t.Fatal(err)
	}
	expired, err = s.ExpireIdleLeases(ctx, run.ID, now.Add(-3*time.Hour))
	if err != nil {
		t.Fatalf("ExpireIdleLeases: %v", err)
	}
	if len(expired) != 1 || expired[0].ID != building.ID {
		t.Errorf("expired %+v after the ticket stalled, want only lease %d", expired, building.ID)
	}
}

func leaseStates(t *testing.T, s *Store, runID int64) map[int64]string {
	t.Helper()
	leases, err := s.ListLeases(context.Background(), runID)
	if err != nil {
		t.Fatal(err)
	}
	out := map[int64]string{}
	for _, l := range leases {
		out[l.ID] = l.State
	}
	return out
}
