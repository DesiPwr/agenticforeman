package tracker

import "testing"

// A quote that a request or decision escaped still finds the criterion it
// quotes, as the ticket has it.
func TestFindCriterionUndoesAddedEscaping(t *testing.T) {
	t.Parallel()
	const (
		quotes = `Each size from "S" to "XL" is sent.`
		plain  = "Each size is sent."
		path   = `The export writes C:\\temp.`
	)
	for _, tc := range []struct {
		name, item, quote string
	}{
		{name: "as the ticket has it", item: quotes, quote: quotes},
		{name: "escaped once", item: quotes, quote: `Each size from \"S\" to \"XL\" is sent.`},
		{name: "escaped twice", item: quotes, quote: `Each size from \\"S\\" to \\"XL\\" is sent.`},
		{name: "escaped three times", item: quotes, quote: `Each size from \\\"S\\\" to \\\"XL\\\" is sent.`},
		{name: "quoted as a string", item: quotes, quote: `"Each size from \"S\" to \"XL\" is sent."`},
		{name: "no quotes", item: plain, quote: plain},
		{name: "a backslash of its own", item: path, quote: path},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := FindCriterion([]string{"Another one.", tc.item}, tc.quote)
			if err != nil || got != tc.item {
				t.Errorf("FindCriterion(%s) = %q, %v; want %q", tc.quote, got, err, tc.item)
			}
		})
	}
}
