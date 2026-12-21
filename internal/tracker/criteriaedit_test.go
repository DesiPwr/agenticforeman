package tracker

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
)

func TestSameCriterionSetsAsideWhitespaceAndQuotes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		a, b string
		want bool
	}{
		{"It shows the total", "It shows the total", true},
		{"It  shows\tthe total ", " It shows the total", true},
		{"The “Save” button is grey", `The "Save" button is grey`, true},
		{"The ‘Save’ button isn’t grey", "The 'Save' button isn't grey", true},
		{"It shows the total", "It shows the sum", false},
		{"It shows the total", "it shows the total", false},
	}
	for _, c := range cases {
		if got := SameCriterion(c.a, c.b); got != c.want {
			t.Errorf("SameCriterion(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

func TestEditItems(t *testing.T) {
	t.Parallel()
	items := []string{"A chargeback is recorded", `The "Search" route finds it`}
	cases := []struct {
		name    string
		edit    CriteriaEdit
		want    []string
		noMatch bool
	}{
		{name: "add", edit: CriteriaEdit{Add: []string{"It is fast"}}, want: append(slices.Clone(items), "It is fast")},
		{name: "add one already there", edit: CriteriaEdit{Add: []string{" A chargeback  is recorded"}}, want: items},
		{name: "remove by text with other quotes", edit: CriteriaEdit{Remove: []string{"The “Search” route finds it"}}, want: items[:1]},
		{name: "remove and add", edit: CriteriaEdit{Remove: []string{items[0]}, Add: []string{"New"}}, want: []string{items[1], "New"}},
		{name: "no match", edit: CriteriaEdit{Remove: []string{"Not on the ticket"}}, noMatch: true},
		{name: "remove every one", edit: CriteriaEdit{Remove: items}, noMatch: true},
	}
	for _, c := range cases {
		got, err := EditItems(items, c.edit)
		if c.noMatch {
			if err == nil {
				t.Errorf("%s: EditItems = %q, want an error", c.name, got)
			}
			continue
		}
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s: EditItems = %q, %v, want %q", c.name, got, err, c.want)
		}
	}
	if _, err := EditItems(items, CriteriaEdit{Remove: []string{"Not on the ticket"}}); !errors.Is(err, ErrNoCriterion) {
		t.Errorf("no match err = %v, want ErrNoCriterion with the reason", err)
	}
}

// descTracker keeps descriptions, as a tracker that can rewrite them.
type descTracker struct {
	desc map[string]string
	drop bool
}

func (d *descTracker) Get(_ context.Context, key string) (Ticket, error) {
	desc, ok := d.desc[key]
	if !ok {
		return Ticket{}, fmt.Errorf("get %s: %w", key, ErrNotFound)
	}
	return Ticket{Key: key, Description: desc}, nil
}

func (d *descTracker) SetDescription(_ context.Context, key, desc string) error {
	if !d.drop {
		d.desc[key] = desc
	}
	return nil
}

func TestEditDescriptionCriteria(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d := &descTracker{desc: map[string]string{"T-1": "Intro.\n\n## Acceptance criteria\n\n* One\n* Two\n\n## Notes\n\nKeep me.\n"}}
	if err := EditDescriptionCriteria(ctx, d, "T-1", CriteriaEdit{Remove: []string{"One"}, Add: []string{"Three"}}); err != nil {
		t.Fatal(err)
	}
	want := "Intro.\n\n## Acceptance criteria\n\n* Two\n* Three\n\n## Notes\n\nKeep me.\n"
	if d.desc["T-1"] != want {
		t.Errorf("description = %q, want %q", d.desc["T-1"], want)
	}
	if err := EditDescriptionCriteria(ctx, d, "T-1", CriteriaEdit{Remove: []string{"Nine"}}); !errors.Is(err, ErrNoCriterion) {
		t.Errorf("no match err = %v, want ErrNoCriterion", err)
	}
	d.drop = true
	if err := EditDescriptionCriteria(ctx, d, "T-1", CriteriaEdit{Add: []string{"Four"}}); !errors.Is(err, ErrReadBack) {
		t.Errorf("dropped write err = %v, want ErrReadBack", err)
	}
}
