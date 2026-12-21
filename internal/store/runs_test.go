package store

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestListRuns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	if got, err := s.ListRuns(ctx, RunRunning); err != nil || len(got) != 0 {
		t.Fatalf("no runs: %v, %v; want none and no error", got, err)
	}
	a, _ := s.CreateRun(ctx, Run{Epic: "A", State: RunRunning})
	if _, err := s.CreateRun(ctx, Run{Epic: "B", State: RunPlanned}); err != nil {
		t.Fatal(err)
	}
	c, _ := s.CreateRun(ctx, Run{Epic: "C", State: RunRunning})
	got, err := s.ListRuns(ctx, RunRunning)
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	var ids []int64
	for _, r := range got {
		ids = append(ids, r.ID)
	}
	if want := []int64{a.ID, c.ID}; !slices.Equal(ids, want) {
		t.Errorf("running runs = %v, want %v", ids, want)
	}
}

func TestAllRunsNewestFirst(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		states []string
		want   []int64
	}{
		{"none", nil, []int64{}},
		{"one", []string{RunPlanned}, []int64{1}},
		{"every state, newest first", []string{RunFinished, RunPlanned, RunRunning, RunStopped}, []int64{4, 3, 2, 1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			s, _ := openTest(t)
			for _, st := range tt.states {
				if _, err := s.CreateRun(ctx, Run{Epic: "E", State: st}); err != nil {
					t.Fatal(err)
				}
			}
			if ids := allRunIDs(t, s); !slices.Equal(ids, tt.want) {
				t.Errorf("runs = %v, want %v", ids, tt.want)
			}
		})
	}
}

func allRunIDs(t *testing.T, s *Store) []int64 {
	t.Helper()
	got, err := s.AllRuns(context.Background())
	if err != nil {
		t.Fatalf("AllRuns: %v", err)
	}
	ids := []int64{}
	for _, r := range got {
		ids = append(ids, r.ID)
	}
	return ids
}

func TestSetRunBase(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	r := mustCreateRun(t, s)
	if r.Base != "" {
		t.Errorf("a new run's base = %q, want none until it starts", r.Base)
	}
	if err := s.SetRunBase(ctx, r.ID, "main"); err != nil {
		t.Fatalf("SetRunBase: %v", err)
	}
	got, err := s.GetRun(ctx, r.ID)
	if err != nil || got.Base != "main" {
		t.Errorf("base = %q, %v; want main", got.Base, err)
	}
	if err := s.SetRunBase(ctx, 999, "main"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing run: %v, want ErrNotFound", err)
	}
}

// The resources page shows the plan usage limits a run started with.
func TestSetRunLimits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	r := mustCreateRun(t, s)
	if r.UsageMax != 0 || r.WeeklyCap != 0 {
		t.Errorf("a new run's limits = %v, %v; want none until it starts", r.UsageMax, r.WeeklyCap)
	}
	if err := s.SetRunLimits(ctx, r.ID, 0.8, 0.95); err != nil {
		t.Fatalf("SetRunLimits: %v", err)
	}
	got, err := s.GetRun(ctx, r.ID)
	if err != nil || got.UsageMax != 0.8 || got.WeeklyCap != 0.95 {
		t.Errorf("limits = %v, %v, %v; want 0.8 and 0.95", got.UsageMax, got.WeeklyCap, err)
	}
	if err := s.SetRunLimits(ctx, 999, 0.8, 0.95); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing run: %v, want ErrNotFound", err)
	}
}

// A run afm left running when it crashed keeps tickets building and their
// leases granted, which nothing would end. InterruptRun ends them.
func TestInterruptRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	other := mustCreateRun(t, s)
	saveSurfaces(t, s, run.ID, "api", "types")
	saveSurfaces(t, s, other.ID, "api")
	saveTickets(t, s, run.ID, map[string]string{"DEV-2": TicketBuilding, "DEV-1": TicketBuilding, "DEV-3": "review"})
	saveTickets(t, s, other.ID, map[string]string{"DEV-9": TicketBuilding})
	api := grantedLease(t, s, run.ID, "api", "DEV-1")
	types := grantedLease(t, s, run.ID, "types", "DEV-3")
	otherLease := grantedLease(t, s, other.ID, "api", "DEV-9")

	keys, err := s.InterruptRun(ctx, run.ID, "afm ended without saying")
	if err != nil {
		t.Fatalf("InterruptRun: %v", err)
	}
	if want := []string{"DEV-1", "DEV-2"}; !slices.Equal(keys, want) {
		t.Errorf("interrupted %v, want %v", keys, want)
	}
	wantTickets(t, s, run.ID, map[string]string{"DEV-1": TicketInterrupted, "DEV-2": TicketInterrupted, "DEV-3": "review"})
	wantTickets(t, s, other.ID, map[string]string{"DEV-9": TicketBuilding})
	states := leaseStates(t, s, run.ID)
	if states[api.ID] != LeaseReleased || states[types.ID] != LeaseReleased {
		t.Errorf("run's leases = %v, want all released", states)
	}
	if got := leaseStates(t, s, other.ID)[otherLease.ID]; got != LeaseGranted {
		t.Errorf("another run's lease = %s, want granted", got)
	}
	if r, _ := s.GetRun(ctx, run.ID); r.State != RunStopped {
		t.Errorf("run state = %s, want %s", r.State, RunStopped)
	}

	// The run is no longer running, so a second call leaves it alone.
	if _, err := s.InterruptRun(ctx, run.ID, "again"); !errors.Is(err, ErrNotFound) {
		t.Errorf("second InterruptRun: err = %v, want ErrNotFound", err)
	}
	if _, err := s.InterruptRun(ctx, 999, "missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing run: err = %v, want ErrNotFound", err)
	}
}

// saveTickets saves each ticket key in its state, with branch afm/<key>.
func saveTickets(t *testing.T, s *Store, runID int64, states map[string]string) {
	t.Helper()
	for key, state := range states {
		if err := s.SaveTicket(context.Background(), Ticket{RunID: runID, Key: key, State: state, Branch: "afm/" + key}); err != nil {
			t.Fatal(err)
		}
	}
}

// wantTickets checks each ticket is in its state and kept its branch.
func wantTickets(t *testing.T, s *Store, runID int64, states map[string]string) {
	t.Helper()
	for key, want := range states {
		tk, err := s.GetTicket(context.Background(), runID, key)
		if err != nil || tk.State != want || tk.Branch != "afm/"+key {
			t.Errorf("run %d %s = %+v, %v; want state %s, branch kept", runID, key, tk, err, want)
		}
	}
}
