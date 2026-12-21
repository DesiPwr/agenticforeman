package tracker

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ErrNoCriterion is returned, wrapped, when a criterion to remove matches
// none of a ticket's, so the edit is refused rather than half made.
var ErrNoCriterion = errors.New("no such criterion")

// CriteriaEdit changes a ticket's Acceptance criteria list: Remove takes
// out each item matching one of its texts, then Add appends each text not
// already there. A criterion is matched as SameCriterion says.
type CriteriaEdit struct {
	Add    []string
	Remove []string
}

// CriteriaWriter edits a ticket's Acceptance criteria list, then reads the
// ticket back and fails unless every Add is there and no Remove is. A
// Remove matching no item wraps ErrNoCriterion and writes nothing. It is
// apart from Tracker because not every tracker can.
type CriteriaWriter interface {
	EditCriteria(ctx context.Context, key string, e CriteriaEdit) error
}

// quoteForms maps each curly, prime or back quote to its straight form,
// since editors and trackers swap one for the other.
var quoteForms = strings.NewReplacer(
	"‘", "'", "’", "'", "‚", "'", "‛", "'", "′", "'", "`", "'",
	"“", `"`, "”", `"`, "„", `"`, "‟", `"`, "″", `"`,
)

// SameCriterion reports whether two criteria are the same text once
// whitespace is collapsed and quotes are made straight.
func SameCriterion(a, b string) bool { return normCriterion(a) == normCriterion(b) }

func normCriterion(s string) string {
	return strings.Join(strings.Fields(quoteForms.Replace(s)), " ")
}

// EditItems applies e to items and returns the new list. A Remove matching
// no item wraps ErrNoCriterion, naming it; so does an edit that would leave
// no criteria, since a ticket without them is held.
func EditItems(items []string, e CriteriaEdit) ([]string, error) {
	out := slices.Clone(items)
	for _, r := range e.Remove {
		match := func(i string) bool { return SameCriterion(i, r) }
		if !slices.ContainsFunc(out, match) {
			return nil, fmt.Errorf("%q is not one of the ticket's criteria: %w", r, ErrNoCriterion)
		}
		out = slices.DeleteFunc(out, match)
	}
	for _, a := range e.Add {
		if a = normCriterion(a); a != "" && !slices.ContainsFunc(out, func(i string) bool { return SameCriterion(i, a) }) {
			out = append(out, a)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("the edit would leave the ticket no criteria: %w", ErrNoCriterion)
	}
	return out, nil
}

// FormatItems is a criteria list as Markdown bullets, as ReplaceCriteria
// takes it.
func FormatItems(items []string) string { return "* " + strings.Join(items, "\n* ") }

// CheckEdited reports whether items, read back after e, carry every Add
// and no Remove.
func CheckEdited(items []string, e CriteriaEdit) error {
	for _, a := range e.Add {
		if !slices.ContainsFunc(items, func(i string) bool { return SameCriterion(i, a) }) {
			return fmt.Errorf("reads back without %q: %w", a, ErrReadBack)
		}
	}
	for _, r := range e.Remove {
		if slices.ContainsFunc(items, func(i string) bool { return SameCriterion(i, r) }) {
			return fmt.Errorf("reads back still with %q: %w", r, ErrReadBack)
		}
	}
	return nil
}

// descriptionEditor is a tracker that keeps criteria in the description.
type descriptionEditor interface {
	Get(ctx context.Context, key string) (Ticket, error)
	DescriptionWriter
}

// EditDescriptionCriteria is EditCriteria for a tracker whose criteria are
// the description's Acceptance criteria section: it rewrites that section
// alone, keeping the rest, and reads the ticket back.
func EditDescriptionCriteria(ctx context.Context, d descriptionEditor, key string, e CriteriaEdit) error {
	t, err := d.Get(ctx, key)
	if err != nil {
		return fmt.Errorf("edit %s's criteria: %w", key, err)
	}
	items, err := EditItems(CriteriaItems(t.Description), e)
	if err != nil {
		return fmt.Errorf("edit %s's criteria: %w", key, err)
	}
	if err := d.SetDescription(ctx, key, ReplaceCriteria(t.Description, FormatItems(items))); err != nil {
		return fmt.Errorf("edit %s's criteria: %w", key, err)
	}
	back, err := d.Get(ctx, key)
	if err != nil {
		return fmt.Errorf("edit %s's criteria: read back: %w", key, err)
	}
	if err := CheckEdited(CriteriaItems(back.Description), e); err != nil {
		return fmt.Errorf("edit %s's criteria: %w", key, err)
	}
	return nil
}
