package plan

import (
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// An answer for XY-4766: the answer named a
// ticket to wait for in words, and afm reads the wait from them itself.
func TestAnswerOrdersReadsAWaitForAnotherTicketsMerge(t *testing.T) {
	t.Parallel()
	incident := "resume XY-4766 only after XY-4770's telos_billing_test.go leak fix merges, then merge main and re-run the check"
	cases := []struct {
		name   string
		option string
		note   string
		hold   []string
		want   []Order
	}{
		{"the incident's words", incident, "", []string{"XY-4766"}, []Order{{Ticket: "XY-4766", After: "XY-4770"}}},
		{"until it merges", "Hold it until XY-9 merges", "", []string{"DEV-1"}, []Order{{Ticket: "DEV-1", After: "XY-9"}}},
		{"once merged", "Build it once XY-9 is merged", "", []string{"DEV-1"}, []Order{{Ticket: "DEV-1", After: "XY-9"}}},
		{"in the note", "Wait", "only after XY-9 merges", []string{"DEV-1"}, []Order{{Ticket: "DEV-1", After: "XY-9"}}},
		{"every held ticket but the one waited for", "after XY-9 merges", "", []string{"DEV-1", "XY-9"}, []Order{{Ticket: "DEV-1", After: "XY-9"}}},
		{"no merge named", "Keep the retry after XY-9 is reviewed", "", []string{"DEV-1"}, nil},
		{"no ticket named", "Resume after the fix merges", "", []string{"DEV-1"}, nil},
		{"nothing held", "after XY-9 merges", "", nil, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			d := store.PersonDecision{ID: 6, Tickets: append([]string{"DEV-1", "XY-4766"}, c.hold...), Hold: c.hold,
				Options: []string{"Other", c.option}, Answer: 2, Note: c.note}
			if got := AnswerOrders(d); !slices.Equal(got, c.want) {
				t.Errorf("AnswerOrders = %+v, want %+v", got, c.want)
			}
		})
	}
}
