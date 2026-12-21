package app

import (
	"context"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// denseFigures keeps a reading and a report for m every 30 seconds from
// from for span.
func denseFigures(t *testing.T, st *store.Store, m store.Machine, from time.Time, span time.Duration) {
	t.Helper()
	ctx := context.Background()
	for at := from; at.Before(from.Add(span)); at = at.Add(30 * time.Second) {
		if _, err := st.AddMachineFigures(ctx, store.MachineFigures{MachineID: m.ID, At: at}); err != nil {
			t.Fatal(err)
		}
		if err := st.AddMachineResources(ctx, store.MachineResources{MachineID: m.ID, At: at, Body: "{}"}); err != nil {
			t.Fatal(err)
		}
	}
}

func figuresCount(t *testing.T, st *store.Store, m store.Machine, from, to time.Time) int {
	t.Helper()
	fs, err := st.ListMachineFigures(context.Background(), m.ID, from)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, f := range fs {
		if f.At.Before(to) {
			n++
		}
	}
	return n
}

// A report keeps the figures inside the window the operator set
// at full detail, thins older ones to one an hour, and drops those past
// the week, so many workers' history stays bounded.
func TestReportsThinFiguresPastTheWindow(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	f.b.cfg.Now = func() time.Time { return now }
	if err := f.st.SetFiguresHours(ctx, 6); err != nil {
		t.Fatal(err)
	}
	m := machineIn(t, f.st, "w1", store.MachineOnline, 2)
	denseFigures(t, f.st, m, now.Add(-10*time.Hour), 10*time.Hour)
	denseFigures(t, f.st, m, now.Add(-8*24*time.Hour), time.Hour)
	report(t, f.b, calmReport("w1", now, 2))
	window := now.Add(-6 * time.Hour)
	if n := figuresCount(t, f.st, m, time.Time{}, now.Add(-7*24*time.Hour)); n != 0 {
		t.Errorf("%d readings older than a week are kept; want none", n)
	}
	if n := figuresCount(t, f.st, m, now.Add(-10*time.Hour), window); n != 4 {
		t.Errorf("%d readings between 10 and 6 hours old are kept; want 4, one an hour", n)
	}
	if n := figuresCount(t, f.st, m, window, now.Add(time.Second)); n != 6*120+1 {
		t.Errorf("%d readings inside the window are kept; want all %d", n, 6*120+1)
	}
	reps, err := f.st.ListMachineResources(ctx, m.ID, time.Time{})
	if err != nil || len(reps) != 4+6*120+1 {
		t.Errorf("%d reports kept, %v; want %d", len(reps), err, 4+6*120+1)
	}
}

// Thinning runs at most once every ten minutes, not on every
// report, so twenty workers reporting every 30 seconds do not each sweep
// the history.
func TestThinningRunsAtMostEveryTenMinutes(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	f.b.cfg.Now = func() time.Time { return now }
	m := machineIn(t, f.st, "w1", store.MachineOnline, 2)
	report(t, f.b, calmReport("w1", now, 2))
	old := now.Add(-30 * time.Hour)
	denseFigures(t, f.st, m, old, time.Hour)
	now = now.Add(time.Minute)
	report(t, f.b, calmReport("w1", now, 2))
	if n := figuresCount(t, f.st, m, old, old.Add(time.Hour)); n != 120 {
		t.Fatalf("a report a minute after the last thin left %d of 120 old readings; want them untouched", n)
	}
	now = now.Add(thinEvery)
	report(t, f.b, calmReport("w1", now, 2))
	if n := figuresCount(t, f.st, m, old, old.Add(time.Hour)); n != 1 {
		t.Errorf("a report ten minutes on left %d old readings; want 1", n)
	}
}
