package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// answeredHold files a decision holding DEV-28 and answers it with answer.
func answeredHold(t *testing.T, h *hookFixture, answer string) store.PersonDecision {
	t.Helper()
	ctx := context.Background()
	d, err := h.st.FilePersonDecision(ctx, store.PersonDecision{RunID: h.run.ID, Asker: "architect",
		Question: "When does DEV-28 resume?", Tickets: []string{"DEV-28"}, Hold: []string{"DEV-28"},
		Options: []string{answer, "resume it now"}, Recommended: 2, Reason: "it is ready"})
	if err != nil {
		t.Fatal(err)
	}
	if d, err = h.st.AnswerPersonDecision(ctx, d.ID, 1, "", "naresh"); err != nil {
		t.Fatal(err)
	}
	return d
}

// A draft that waits on a held ticket's contract, while that ticket is
// held until the draft merges, is a circular wait: the inbox and Home say
// so, naming both tickets, the contract and the ways out, not only "waits
// on".
func TestACircularWaitBetweenAHeldTicketAndADraftShows(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		waits string
		setup func(*testing.T, *hookFixture)
	}{
		{name: "an answered decision holds it", waits: "waits for decision 1, answered by naresh, to be applied",
			setup: func(t *testing.T, h *hookFixture) {
				t.Helper()
				answeredHold(t, h, "resume DEV-28 only after DEV-31's fix merges")
			}},
		{name: "its hold says so", waits: "held until DEV-31 is merged"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := planLineFixture(t, pack.MergeInOrder, ordersAPI, map[string]bool{"orders-api": true}, nil)
			setTicket(t, h, store.Ticket{Key: "DEV-28", State: scheduler.StateHeld, Waits: tt.waits, Branch: "afm/dev-28", PR: 8})
			if tt.setup != nil {
				tt.setup(t, h)
			}
			h.poll(t)
			wantCircular(t, h)
		})
	}
}

// wantCircular checks DEV-31's circular wait on DEV-28 shows in the inbox,
// with both tickets, the contract and the ways out, and on Home.
func wantCircular(t *testing.T, h *hookFixture) {
	t.Helper()
	got := reasons(t, h.backendFixture)["DEV-31"]
	for _, want := range []string{"circular: circular wait", "DEV-28", "orders-api", "DEV-31 merges",
		"afm merge DEV-31 --ahead-of-order", "let DEV-28 go first"} {
		if !strings.Contains(got, want) {
			t.Errorf("DEV-31's inbox item = %q, want it to say %q", got, want)
		}
	}
	home, err := h.b.Home(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	items := homeCard(t, home, fixtureEpic).NeedsMe.Items
	if !slices.ContainsFunc(items, func(it api.NeedItem) bool {
		return it.Ticket == "DEV-31" && strings.Contains(it.Text, "circular wait")
	}) {
		t.Errorf("Home's needs-me = %+v, want DEV-31's circular wait", items)
	}
}

// A held ticket whose hold names no merge of the draft is no circular
// wait: the draft only waits on it, as before.
func TestAHoldNamingNoMergeIsNoCircularWait(t *testing.T) {
	t.Parallel()
	h := planLineFixture(t, pack.MergeInOrder, ordersAPI, map[string]bool{"orders-api": true}, nil)
	setTicket(t, h, store.Ticket{Key: "DEV-28", State: scheduler.StateHeld, Waits: "DEV-31's author is away", Branch: "afm/dev-28", PR: 8})
	h.poll(t)
	if got := reasons(t, h.backendFixture)["DEV-31"]; strings.Contains(got, "circular") {
		t.Errorf("DEV-31's inbox item = %q, want no circular wait", got)
	}
}

// openHold files an open decision holding DEV-28 whose first option holds
// it until DEV-31 merges.
func openHold(t *testing.T, h *hookFixture) store.PersonDecision {
	t.Helper()
	d, err := h.st.FilePersonDecision(context.Background(), store.PersonDecision{RunID: h.run.ID, Asker: "architect",
		Question: "When does DEV-28 resume?", Tickets: []string{"DEV-28"}, Hold: []string{"DEV-28"},
		Options: []string{"resume DEV-28 only after DEV-31's fix merges", "resume it now"}, Recommended: 2, Reason: "it is ready"})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// Answering that DEV-28 waits until DEV-31 merges, while DEV-31 already
// waits for DEV-28 to merge, is refused at answer time, naming both
// tickets, the contract and the ways out. The decision stays open for
// another answer.
func TestAnAnswerThatMakesTwoTicketsWaitOnEachOtherIsRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, o := range []api.AnswerOptions{
		{Option: "1", By: "naresh"},
		{Option: "2", Note: "but only after DEV-31 merges", By: "naresh"},
	} {
		h := planLineFixture(t, pack.MergeInOrder, ordersAPI, map[string]bool{"orders-api": true}, nil)
		setTicket(t, h, store.Ticket{Key: "DEV-28", State: scheduler.StateHeld, Waits: "waits for a decision", Branch: "afm/dev-28", PR: 8})
		d := openHold(t, h)
		_, err := h.b.AnswerDecision(ctx, d.ID, o)
		if !errors.Is(err, api.ErrConflict) {
			t.Fatalf("answer %+v: err = %v, want a conflict", o, err)
		}
		for _, want := range []string{"DEV-28", "DEV-31", "orders-api", "wait on each other",
			"afm merge DEV-31 --ahead-of-order", "let DEV-28 go first"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("answer %+v: err = %q, want it to say %q", o, err, want)
			}
		}
		if got, err := h.st.PersonDecisionByID(ctx, d.ID); err != nil || got.State != store.PersonDecisionOpen {
			t.Errorf("decision = %+v, %v; want it still open", got, err)
		}
	}
}

// An answer that holds nothing until the other merges, or that waits for
// one already merged, is taken as before.
func TestAnAnswerWithNoCircularWaitIsTaken(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, tt := range []struct {
		name   string
		option string
		dev31  string
	}{
		{name: "resume now", option: "2", dev31: scheduler.StateReview},
		{name: "the other merged already", option: "1", dev31: scheduler.StateDone},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := planLineFixture(t, pack.MergeInOrder, ordersAPI, map[string]bool{"orders-api": true}, nil)
			setTicket(t, h, store.Ticket{Key: "DEV-28", State: scheduler.StateHeld, Waits: "waits for a decision", Branch: "afm/dev-28", PR: 8})
			setTicket(t, h, store.Ticket{Key: "DEV-31", State: tt.dev31, Branch: "afm/dev-31", PR: 10})
			d := openHold(t, h)
			if _, err := h.b.AnswerDecision(ctx, d.ID, api.AnswerOptions{Option: tt.option, By: "naresh"}); err != nil {
				t.Fatalf("answer %s: %v", tt.option, err)
			}
		})
	}
}
