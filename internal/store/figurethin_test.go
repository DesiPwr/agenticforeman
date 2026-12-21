package store

import (
	"context"
	"testing"
	"time"
)

// Figures older than the full-detail window are thinned to one
// reading per machine per hour, the first of each hour, so history from
// many workers does not grow without limit; newer ones are untouched.
func TestOldFiguresAreThinnedToOneAnHour(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	machines := []Machine{mustMachine(t, s, "a"), mustMachine(t, s, "b")}
	start := figuresAt.Add(-3 * time.Hour)
	// Every 30 seconds for three hours, from both machines.
	for i := range 360 {
		addReading(t, s, machines, start.Add(time.Duration(i)*30*time.Second), i)
	}
	before := start.Add(2 * time.Hour) // the first two hours are past the window
	n, err := s.ThinMachineFigures(ctx, before)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2*(240-2) {
		t.Errorf("thinned %d figures; want %d (all but one an hour of two hours, two machines)", n, 2*(240-2))
	}
	if n, err := s.ThinMachineResources(ctx, before); err != nil || n != 2*(240-2) {
		t.Errorf("thinned %d reports, %v; want %d", n, err, 2*(240-2))
	}
	for _, m := range machines {
		checkThinned(t, s, m, start)
	}
	// Thinning again deletes nothing more.
	if n, err := s.ThinMachineFigures(ctx, before); err != nil || n != 0 {
		t.Errorf("a second thin removed %d, %v; want none", n, err)
	}
}

// addReading adds figures with slots busy n, and a whole report, for each
// of machines at at.
func addReading(t *testing.T, s *Store, machines []Machine, at time.Time, n int) {
	t.Helper()
	ctx := context.Background()
	for _, m := range machines {
		if _, err := s.AddMachineFigures(ctx, MachineFigures{MachineID: m.ID, At: at, SlotsBusy: n}); err != nil {
			t.Fatal(err)
		}
		if err := s.AddMachineResources(ctx, MachineResources{MachineID: m.ID, At: at, Body: "{}"}); err != nil {
			t.Fatal(err)
		}
	}
}

// checkThinned checks m keeps the first reading of each of the two thinned
// hours from start, and the last hour's 120 at full detail.
func checkThinned(t *testing.T, s *Store, m Machine, start time.Time) {
	t.Helper()
	ctx := context.Background()
	fs, err := s.ListMachineFigures(ctx, m.ID, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) != 2+120 {
		t.Fatalf("%s keeps %d figures; want 2 thinned and 120 at full detail", m.Name, len(fs))
	}
	if fs[0].SlotsBusy != 0 || fs[1].SlotsBusy != 120 || !fs[0].At.Equal(start) {
		t.Errorf("%s kept %+v, %+v; want the first reading of each hour", m.Name, fs[0], fs[1])
	}
	rs, err := s.ListMachineResources(ctx, m.ID, time.Time{})
	if err != nil || len(rs) != 2+120 {
		t.Errorf("%s keeps %d reports, %v; want 122", m.Name, len(rs), err)
	}
}

// The full-detail window is a setting, kept beside the link
// hours without touching them, within an hour and the week figures last.
func TestTheFiguresWindowIsASetting(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	w, err := s.WorkerSettings(ctx)
	if err != nil || w.FiguresHours != DefaultFiguresHours || w.LinkHours != DefaultLinkHours {
		t.Fatalf("defaults = %+v, %v", w, err)
	}
	if err := s.SetFiguresHours(ctx, 6); err != nil {
		t.Fatal(err)
	}
	if err := s.SetWorkerSettings(ctx, WorkerSettings{LinkHours: 12}); err != nil {
		t.Fatal(err)
	}
	if w, err := s.WorkerSettings(ctx); err != nil || w.FiguresHours != 6 || w.LinkHours != 12 {
		t.Errorf("settings = %+v, %v; want 6 figures hours and 12 link hours", w, err)
	}
	for _, bad := range []int{0, -1, MaxFiguresHours + 1} {
		if err := s.SetFiguresHours(ctx, bad); err == nil {
			t.Errorf("SetFiguresHours(%d) was kept", bad)
		}
	}
}
