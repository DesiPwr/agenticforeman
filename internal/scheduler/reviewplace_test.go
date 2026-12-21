package scheduler

import (
	"errors"
	"strings"
	"testing"
)

// The review gate runs where the ticket was built unless that machine
// lacks a connector the review needs; then it goes to the machine with
// the connectors and the most room.
func TestPlaceReview(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		builder string
		need    []string
		cands   []ReviewCandidate
		want    string
		says    []string
		err     bool
	}{
		{name: "the builder, by default", builder: "ann", cands: []ReviewCandidate{{Machine: "ann"}, {Machine: "bob", FreeSlots: 3}},
			want: "ann", says: []string{"ann built the ticket"}},
		{name: "the builder, holding what the review needs, with its build slot", builder: "ann", need: []string{"pg"},
			cands: []ReviewCandidate{{Machine: "ann", Connectors: []string{"pg", "linear"}}, {Machine: "bob", FreeSlots: 2, Connectors: []string{"pg"}}},
			want:  "ann"},
		{name: "a machine with the connector the builder lacks", builder: "ann", need: []string{"pg"},
			cands: []ReviewCandidate{{Machine: "ann", FreeSlots: 2}, {Machine: "bob", FreeSlots: 1, Connectors: []string{"pg"}}},
			want:  "bob", says: []string{"ann lacks pg", "bob has"}},
		{name: "most free slots, then by name", builder: "ann", need: []string{"pg"},
			cands: []ReviewCandidate{{Machine: "ann"}, {Machine: "dan", FreeSlots: 1, Connectors: []string{"pg"}},
				{Machine: "cat", FreeSlots: 2, Connectors: []string{"pg"}}, {Machine: "bob", FreeSlots: 2, Connectors: []string{"pg"}}},
			want: "bob"},
		{name: "one with the connector but no free slot is ruled out", builder: "ann", need: []string{"pg"},
			cands: []ReviewCandidate{{Machine: "ann"}, {Machine: "bob", Connectors: []string{"pg"}}},
			err:   true, says: []string{"bob has no free slot", "ann lacks pg"}},
		{name: "the builder is not a candidate", builder: "ann",
			cands: []ReviewCandidate{{Machine: "bob", FreeSlots: 1}}, want: "bob"},
		{name: "none at all", builder: "ann", err: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			p, err := PlaceReview(c.builder, c.need, c.cands)
			if c.err {
				if !errors.Is(err, ErrNoReviewMachine) {
					t.Fatalf("PlaceReview = %+v, %v; want ErrNoReviewMachine", p, err)
				}
				wantSays(t, err.Error(), c.says)
				return
			}
			if err != nil || p.Machine != c.want || p.Why == "" {
				t.Fatalf("PlaceReview = %+v, %v; want %s, with a reason", p, err, c.want)
			}
			wantSays(t, p.Why, c.says)
		})
	}
}

// wantSays checks text says each of says.
func wantSays(t *testing.T, text string, says []string) {
	t.Helper()
	for _, s := range says {
		if !strings.Contains(text, s) {
			t.Errorf("%q; want it to say %q", text, s)
		}
	}
}
