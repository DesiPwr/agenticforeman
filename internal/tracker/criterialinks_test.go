package tracker

import (
	"errors"
	"slices"
	"testing"
)

const linked = "The [export guide](https://example.com/docs/export_(v2)) says `acme_export` is **required**, see <https://example.com/faq>"

func TestSameCriterionSetsAsideFormatting(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, a, b string
		want       bool
	}{
		{"link quoted as its text", linked, "The export guide says acme_export is required, see https://example.com/faq", true},
		{"link target in angle brackets", "See [the guide](<https://example.com/a>)", "See [the guide](https://example.com/a)", true},
		{"autolinked URL", "See [https://example.com/a](https://example.com/a)", "See https://example.com/a", true},
		{"emphasis", "It is *never* _ever_ ~~not~~ __shown__", "It is never ever not shown", true},
		{"escaped quotes and marks", `The \"Save\" button \[sic\] is grey`, `The "Save" button [sic] is grey`, true},
		{"entities", "Terms &amp; &quot;conditions&quot;", `Terms & "conditions"`, true},
		{"check box", "[ ] It is grey", "It is grey", true},
		{"links to different places", "See [the guide](https://example.com/a)", "See [the guide](https://example.com/b)", false},
		{"other words", "See [the guide](https://example.com/a)", "See the manual", false},
		{"underscores inside a name", "Set acme_max_size", "Set acmemaxsize", false},
		{"arithmetic", "It shows 2 * 3 * 4", "It shows 2 3 4", false},
	} {
		if got := SameCriterion(c.a, c.b); got != c.want {
			t.Errorf("%s: SameCriterion(%q, %q) = %v, want %v", c.name, c.a, c.b, got, c.want)
		}
	}
}

func TestEditItemsKeepsFormatting(t *testing.T) {
	t.Parallel()
	got, err := EditItems([]string{"One", linked}, CriteriaEdit{
		Remove: []string{"The export guide says acme_export is required, see https://example.com/faq"},
		Add:    []string{"Keep `this`  and “that”"},
	})
	if want := []string{"One", "Keep `this` and “that”"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("EditItems = %q, %v; want %q", got, err, want)
	}
}

// A quote without its links that fits two criteria is refused rather than
// taking both.
func TestFindCriterionRefusesAnAmbiguousQuote(t *testing.T) {
	t.Parallel()
	items := []string{"See [the guide](https://example.com/a)", "See [the guide](https://example.com/b)"}
	if got, err := FindCriterion(items, items[1]); err != nil || got != items[1] {
		t.Errorf("exact: FindCriterion = %q, %v; want %q", got, err, items[1])
	}
	for _, q := range []string{"See the guide", "See the manual"} {
		if got, err := FindCriterion(items, q); !errors.Is(err, ErrNoCriterion) {
			t.Errorf("FindCriterion(%q) = %q, %v; want ErrNoCriterion", q, got, err)
		}
	}
	if got, err := EditItems(items, CriteriaEdit{Remove: []string{"See the guide"}}); !errors.Is(err, ErrNoCriterion) {
		t.Errorf("EditItems = %q, %v; want ErrNoCriterion", got, err)
	}
}
