package app

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// afm first marks a ticket of the run first and --clear takes the mark off;
// status and the Work board show which tickets are first.
func TestMarkingATicketFirstShowsInStatusAndWork(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	ref := api.RunRef(f.run.ID)
	got, err := f.b.MarkFirst(ctx, ref, api.FirstOptions{Tickets: []string{"DEV-29", "DEV-31"}, By: "naresh"})
	if err != nil || got.RunID != f.run.ID || !slices.Equal(got.First, []string{"DEV-29", "DEV-31"}) {
		t.Fatalf("MarkFirst = %+v, %v; want DEV-29 and DEV-31 first", got, err)
	}
	evs, err := f.st.ListKindEvents(ctx, f.run.ID, scheduler.EventTicketFirst)
	if err != nil || len(evs) != 2 || evs[0].Body != "naresh" {
		t.Fatalf("first events = %+v, %v; want two, by naresh", evs, err)
	}
	if got, err = f.b.MarkFirst(ctx, ref, api.FirstOptions{Tickets: []string{"DEV-31"}, Clear: true, By: "naresh"}); err != nil ||
		!slices.Equal(got.First, []string{"DEV-29"}) {
		t.Fatalf("clearing DEV-31 = %+v, %v; want DEV-29 alone first", got, err)
	}
	firstShown(t, f, "DEV-29")
}

// firstShown checks that status, the ticket list and the Work board show
// key alone as first in f's run.
func firstShown(t *testing.T, f *backendFixture, key string) {
	t.Helper()
	ctx := context.Background()
	ref := api.RunRef(f.run.ID)
	st, err := f.b.RunStatus(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range st.Tickets {
		if tk.First != (tk.Key == key) {
			t.Errorf("status %s first = %v, want only %s", tk.Key, tk.First, key)
		}
	}
	if !strings.Contains(st.Text, "First: "+key+" (") {
		t.Errorf("status text %q, want a First line naming %s alone", st.Text, key)
	}
	ts, err := f.b.Tickets(ctx, ref)
	if err != nil || !slices.ContainsFunc(ts, func(x api.Ticket) bool { return x.Key == key && x.First }) {
		t.Errorf("tickets = %+v, %v; want %s first", ts, err, key)
	}
	w, err := f.b.Work(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range w.Tickets {
		if x.Run == f.run.ID && x.First != (x.Key == key) {
			t.Errorf("Work: %s first = %v, want only %s", x.Key, x.First, key)
		}
	}
}

// A run with nothing marked says nothing of first tickets.
func TestStatusWithNothingMarkedHasNoFirstLine(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	st, err := f.b.RunStatus(context.Background(), api.RunRef(f.run.ID))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(st.Text, "First:") {
		t.Errorf("status text %q, want no First line", st.Text)
	}
}

// afm first marks only tickets in the run, of a run that can still build.
func TestMarkFirstRefusals(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	if _, err := f.b.MarkFirst(ctx, api.RunRef(f.run.ID), api.FirstOptions{Tickets: []string{"DEV-99"}}); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("marking a ticket not in the run: err = %v, want not found", err)
	}
	for _, state := range []string{store.RunPlanned, store.RunFinished} {
		r, err := f.st.CreateRun(ctx, store.Run{Epic: "E", StartedBy: "n", State: state, Repo: "o/r"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.b.MarkFirst(ctx, api.RunRef(r.ID), api.FirstOptions{Tickets: []string{"DEV-1"}}); !errors.Is(err, api.ErrConflict) {
			t.Errorf("marking in a %s run: err = %v, want a conflict", state, err)
		}
	}
	if evs, _ := f.st.ListKindEvents(ctx, f.run.ID, scheduler.EventTicketFirst); len(evs) != 0 {
		t.Errorf("first events = %+v, want none for a refused mark", evs)
	}
}

// afm run --continue <run> --first <KEY> adds the ticket and marks it
// first; a ticket added by hand counts as in the run for afm first.
func TestAddingATicketFirstMarksIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	ref := api.RunRef(f.run.ID)
	if _, err := f.b.AddRunTickets(ctx, ref, api.AddTicketsOptions{Tickets: []string{"OPS-7"}, By: "naresh", First: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.b.AddRunTickets(ctx, ref, api.AddTicketsOptions{Tickets: []string{"OPS-8"}, By: "naresh"}); err != nil {
		t.Fatal(err)
	}
	evs, err := f.st.ListKindEvents(ctx, f.run.ID, scheduler.EventTicketFirst, scheduler.EventTicketFirstCleared)
	if err != nil || !slices.Equal(slices.Sorted(maps.Keys(scheduler.FirstMarks(evs))), []string{"OPS-7"}) {
		t.Fatalf("first events = %+v, %v; want OPS-7 alone marked", evs, err)
	}
	got, err := f.b.MarkFirst(ctx, ref, api.FirstOptions{Tickets: []string{"OPS-8"}})
	if err != nil || !slices.Equal(got.First, []string{"OPS-7", "OPS-8"}) {
		t.Errorf("marking OPS-8, added by hand = %+v, %v; want both first", got, err)
	}
}
