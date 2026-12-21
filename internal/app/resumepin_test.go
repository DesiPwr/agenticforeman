package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A resume with --on pins the held ticket to that machine as it resumes it,
// and --on any removes the pin.
func TestResumeOnPinsAHeldTicketAndAnyUnpinsIt(t *testing.T) {
	t.Parallel()
	f, _ := resumeFixture(t)
	stallHeld(t, f)
	ctx := context.Background()
	if _, err := f.st.CreateMachine(ctx, store.Machine{Name: "ann-mbp", State: store.MachineOnline}); err != nil {
		t.Fatal(err)
	}
	got, err := f.b.Resume(ctx, api.Latest, "DEV-31", api.ResumeOptions{By: "ana", On: "ann-mbp"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "Todo" || !strings.Contains(got.Pinned, "ann-mbp") {
		t.Errorf("Resume = %+v; want DEV-31 back in Todo and pinned to ann-mbp", got)
	}
	if p, err := f.st.TicketPin(ctx, "DEV-31"); err != nil || p.Machine != "ann-mbp" || p.By != "ana" {
		t.Errorf("pin = %+v, %v; want ann-mbp, by ana", p, err)
	}
	// Queued now, not held: --on still moves its pin, without a resume.
	got, err = f.b.Resume(ctx, api.Latest, "DEV-31", api.ResumeOptions{By: "ana", On: api.PinAny})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "" || !strings.Contains(got.Pinned, "placement") {
		t.Errorf("Resume = %+v; want only the pin removed, saying placement chooses again", got)
	}
	if _, err := f.st.TicketPin(ctx, "DEV-31"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("pin after --on any: %v; want none", err)
	}
	if _, err := f.b.Resume(ctx, api.Latest, "DEV-31", api.ResumeOptions{By: "ana", On: scheduler.Conductor}); err != nil {
		t.Errorf("pin to the conductor: %v", err)
	}
	if p, _ := f.st.TicketPin(ctx, "DEV-31"); p.Machine != scheduler.Conductor {
		t.Errorf("pin = %+v; want the conductor", p)
	}
}

// A run started with --on pins each of its tickets before it builds any,
// and one naming a machine that cannot ever build is refused, pinning
// none.
func TestARunOnAMachinePinsItsTickets(t *testing.T) {
	t.Parallel()
	f, _ := resumeFixture(t)
	ctx := context.Background()
	if _, err := f.st.CreateMachine(ctx, store.Machine{Name: "ann-mbp", State: store.MachineOnline}); err != nil {
		t.Fatal(err)
	}
	if err := f.b.pinRunTickets(ctx, api.RunOptions{Tickets: []string{"DEV-1", "DEV-2"}, On: "ann-mbp"}); err != nil {
		t.Fatal(err)
	}
	pins, err := f.st.ListPins(ctx)
	if err != nil || len(pins) != 2 || pins[0].Machine != "ann-mbp" || pins[1].Ticket != "DEV-2" || pins[0].By != "operator" {
		t.Errorf("pins = %+v, %v; want DEV-1 and DEV-2 on ann-mbp, by the operator", pins, err)
	}
	err = f.b.pinRunTickets(ctx, api.RunOptions{Tickets: []string{"DEV-3"}, On: "ghost"})
	if !errors.Is(err, api.ErrInvalid) {
		t.Errorf("a run on ghost: %v; want refused as invalid", err)
	}
	if _, err := f.st.TicketPin(ctx, "DEV-3"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("DEV-3 pinned after a refusal: %v", err)
	}
	if err := f.b.pinRunTickets(ctx, api.RunOptions{Tickets: []string{"DEV-4"}}); err != nil {
		t.Errorf("a run with no --on: %v", err)
	}
}

// A pin to a machine that does not exist, or is removed or declined, is
// refused as it is set, saying why, and changes nothing.
func TestResumeOnRefusesAMachineThatCannotEverBuild(t *testing.T) {
	t.Parallel()
	f, q := resumeFixture(t)
	stallHeld(t, f)
	ctx := context.Background()
	for _, m := range []store.Machine{{Name: "gone", State: store.MachineRemoved}, {Name: "no", State: store.MachineDeclined}} {
		if _, err := f.st.CreateMachine(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	for machine, want := range map[string]string{"ghost": "no machine named ghost", "gone": "removed", "no": "declined"} {
		_, err := f.b.Resume(ctx, api.Latest, "DEV-31", api.ResumeOptions{By: "ana", On: machine})
		if !errors.Is(err, api.ErrInvalid) || !strings.Contains(err.Error(), want) {
			t.Errorf("pin to %s: %v; want refused as invalid, saying %q", machine, err, want)
		}
	}
	if _, err := f.st.TicketPin(ctx, "DEV-31"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("pin after refusals: %v; want none", err)
	}
	if len(q.moves) != 0 {
		t.Errorf("tracker moves = %v; want none, the resume refused", q.moves)
	}
}

// heldPinned is a fixture with DEV-31 held, machines ann-mbp and bo-mini
// online, and DEV-31 pinned by bo to before, or to none when it is "".
func heldPinned(t *testing.T, before string) (*backendFixture, *fakeQueue) {
	t.Helper()
	ctx := context.Background()
	f, q := resumeFixture(t)
	stallHeld(t, f)
	for _, m := range []string{"ann-mbp", "bo-mini"} {
		if _, err := f.st.CreateMachine(ctx, store.Machine{Name: m, State: store.MachineOnline}); err != nil {
			t.Fatal(err)
		}
	}
	if before == "" {
		return f, q
	}
	if err := f.st.PinTicket(ctx, store.Pin{Ticket: "DEV-31", Machine: before, By: "bo"}); err != nil {
		t.Fatal(err)
	}
	return f, q
}

// pinChanges are the pin changes a resume with --on makes: before is the
// pin DEV-31 had, on the --on given, want the pin it has after.
var pinChanges = []struct{ name, before, on, want string }{
	{"a new pin", "", "ann-mbp", "ann-mbp"},
	{"a moved pin", "bo-mini", "ann-mbp", "ann-mbp"},
	{"unpinned", "bo-mini", api.PinAny, ""},
}

// A resume with --on sets the pin before it resumes, so the run it starts
// never places the ticket while the old pin, or none, still stands.
func TestResumeOnPinsBeforeItResumes(t *testing.T) {
	t.Parallel()
	for _, tc := range pinChanges {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			f, q := heldPinned(t, tc.before)
			var atMove string
			q.onMove = func(string) {
				p, _ := f.st.TicketPin(ctx, "DEV-31")
				atMove = p.Machine
			}
			if _, err := f.b.Resume(ctx, api.Latest, "DEV-31", api.ResumeOptions{By: "ana", On: tc.on}); err != nil {
				t.Fatal(err)
			}
			if atMove != tc.want {
				t.Errorf("pin as the tracker moved = %q; want %q, set before the resume", atMove, tc.want)
			}
		})
	}
}

// A resume with --on refused once it changed the pin, here as the tracker
// fails the move, puts the pin the ticket had back.
func TestARefusedResumeOnPutsTheOldPinBack(t *testing.T) {
	t.Parallel()
	for _, tc := range pinChanges {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			f, q := heldPinned(t, tc.before)
			q.err = errors.New("the tracker is down")
			if _, err := f.b.Resume(ctx, api.Latest, "DEV-31", api.ResumeOptions{By: "ana", On: tc.on}); err == nil {
				t.Fatal("a resume whose tracker move failed succeeded")
			}
			p, err := f.st.TicketPin(ctx, "DEV-31")
			want := store.Pin{Machine: tc.before}
			if tc.before != "" {
				want.By = "bo"
			}
			if (err != nil && !errors.Is(err, store.ErrNotFound)) || p.Machine != want.Machine || p.By != want.By {
				t.Errorf("pin after a refused resume = %+v, %v; want %q by %q, as before", p, err, want.Machine, want.By)
			}
		})
	}
}
