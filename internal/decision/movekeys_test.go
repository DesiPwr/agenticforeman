package decision

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A builder asked to move a criterion "to 69", decision 69 being the one
// that proposed a question ticket, not a ticket request. A decision number that names no
// ticket a request of the run files is refused with why; one whose ticket
// is filed becomes its key; one still pending stays and waits.
func TestResolveMovesChecksEachDecisionNumber(t *testing.T) {
	st, run := openStore(t)
	ctx := context.Background()
	question, err := File(ctx, st, run44(run.ID))
	if err != nil {
		t.Fatal(err)
	}
	pending := fileRequest(t, st, run.ID, Request{Ticket: "XY-4876", Summary: "Follow-up", Criteria: []string{"It works"}})
	filed := fileRequest(t, st, run.ID, Request{Ticket: "XY-4876", Summary: "Split", Criterion: "It splits"})
	if _, err := st.AppendEvent(ctx, store.Event{RunID: run.ID, Kind: EventApplied, Subject: "XY-4876",
		Body: `{"decision_id":` + id(filed) + `,"step":"filed","filed":"XY-4900"}`}); err != nil {
		t.Fatal(err)
	}
	moving := fileRequest(t, st, run.ID, Request{Ticket: "XY-4876", Summary: "Move", Criterion: orbit, MoveTo: []string{"XY-4080"}})
	rejected := fileRequest(t, st, run.ID, Request{Ticket: "XY-4876", Summary: "Rejected", Criteria: []string{"It works"}})
	if _, err := Answer(ctx, st, rejected, "2", "", "naresh", "cli"); err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateRun(ctx, store.Run{Epic: "DEV-2", StartedBy: "naresh", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	elsewhere := fileRequest(t, st, other.ID, Request{Ticket: "DEV-9", Summary: "Elsewhere", Criteria: []string{"It works"}})

	tests := []struct {
		name    string
		moveTo  []string
		want    []string
		pending []int64
		refuse  string
	}{
		{name: "a key", moveTo: []string{"XY-4080"}, want: []string{"XY-4080"}},
		{name: "a filed request", moveTo: []string{id(filed), "XY-4080"}, want: []string{"XY-4900", "XY-4080"}},
		{name: "a pending request", moveTo: []string{id(pending)}, want: []string{id(pending)}, pending: []int64{pending}},
		{name: "a question's decision", moveTo: []string{id(question.ID)}, refuse: "is not a ticket request"},
		{name: "no such decision", moveTo: []string{"9999"}, refuse: "no decision 9999"},
		{name: "a move", moveTo: []string{id(moving)}, refuse: "files no ticket"},
		{name: "a rejected request", moveTo: []string{id(rejected)}, refuse: "files no ticket"},
		{name: "another run's", moveTo: []string{id(elsewhere)}, refuse: "another run"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := Request{Ticket: "XY-4876", Summary: "Move it", Criterion: orbit, MoveTo: tt.moveTo}
			got, err := ResolveMoves(ctx, st, run.ID, r)
			assertResolved(t, got, err, tt.want, tt.pending, tt.refuse)
		})
	}
}

// assertResolved checks ResolveMoves refused with refuse, or, with refuse
// empty, moves to want with pending still waiting.
func assertResolved(t *testing.T, got Request, err error, want []string, pending []int64, refuse string) {
	t.Helper()
	if refuse != "" {
		if !errors.Is(err, ErrNotTicket) || !strings.Contains(err.Error(), refuse) {
			t.Fatalf("ResolveMoves err = %v, want ErrNotTicket saying %q", err, refuse)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.MoveTo, want) || !slices.Equal(got.PendingMoves(), pending) {
		t.Errorf("move to %v, pending %v; want %v, %v", got.MoveTo, got.PendingMoves(), want, pending)
	}
}

// A request moving to a pending request's ticket names that ticket in
// words, never a bare decision number, and its decision's tickets are
// tracker keys only.
func TestAPendingMoveIsNamedInWords(t *testing.T) {
	st, run := openStore(t)
	r := Request{Ticket: "XY-4876", Summary: "Move it", Criterion: orbit, MoveTo: []string{"XY-4080", "72"}}
	if got := r.MoveKeys(); !slices.Equal(got, []string{"XY-4080"}) {
		t.Errorf("MoveKeys = %v, want XY-4080", got)
	}
	if w := r.What(); !strings.Contains(w, "to XY-4080, the ticket decision 72 files") {
		t.Errorf("What = %q, want decision 72 named in words", w)
	}
	d, err := FileRequest(context.Background(), st, run.ID, r)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(d.Tickets, []string{"XY-4876", "XY-4080"}) {
		t.Errorf("tickets = %v, want the tracker keys alone", d.Tickets)
	}
}

// The hub asks which keys the tracker can read and the conductor answers:
// each ask is unanswered until its answer is recorded.
func TestKeyAsksAndAnswers(t *testing.T) {
	st, run := openStore(t)
	ctx := context.Background()
	a, err := AskKeys(ctx, st, run.ID, "XY-4876", "builder-XY-4876", []string{"XY-4080", "nope"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := KeysAnswer(ctx, st, run.ID, a); ok || err != nil {
		t.Fatalf("KeysAnswer before any = %v, %v", ok, err)
	}
	asks, err := UnansweredKeyAsks(ctx, st, run.ID)
	if err != nil || len(asks) != 1 || asks[0].ID != a || !slices.Equal(asks[0].Keys, []string{"XY-4080", "nope"}) || asks[0].Agent != "builder-XY-4876" {
		t.Fatalf("unanswered = %+v, %v", asks, err)
	}
	want := KeysRead{Asked: a, Unreadable: []UnreadableKey{{Key: "nope", Why: "not found"}}}
	if err := AnswerKeys(ctx, st, run.ID, want); err != nil {
		t.Fatal(err)
	}
	got, ok, err := KeysAnswer(ctx, st, run.ID, a)
	if !ok || err != nil || !slices.Equal(got.Unreadable, want.Unreadable) {
		t.Errorf("KeysAnswer = %+v, %v, %v", got, ok, err)
	}
	if asks, err := UnansweredKeyAsks(ctx, st, run.ID); err != nil || len(asks) != 0 {
		t.Errorf("unanswered after the answer = %+v, %v", asks, err)
	}
}

func fileRequest(t *testing.T, st *store.Store, runID int64, r Request) int64 {
	t.Helper()
	d, err := FileRequest(context.Background(), st, runID, r)
	if err != nil {
		t.Fatal(err)
	}
	return d.ID
}

func id(n int64) string { return strconv.FormatInt(n, 10) }
