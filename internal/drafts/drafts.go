// Package drafts takes an intake's drafted tickets from a person's approval
// to the tracker: each draft is approved, edited or dropped, and only once
// every draft is decided are the approved ones created under the epic,
// linked, and read back. Nothing reaches the tracker before that.
package drafts

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// State is where a draft is on its way to the tracker.
type State string

// States. Held is a ticket created in the tracker whose read-back did not
// show its criteria or clauses: it is left for a person, not kept as done.
const (
	StateDraft    State = "draft"
	StateApproved State = "approved"
	StateDropped  State = "dropped"
	StateCreated  State = "created"
	StateHeld     State = "held"
)

// Approval is the approval setting for drafts: a person approves each, or
// they are approved as they arrive.
type Approval string

// Approval settings; a person is the default.
const (
	ApprovalHuman Approval = "human"
	ApprovalAuto  Approval = "auto"
)

// ParseApproval reads a pack's approval setting, "" meaning a person.
func ParseApproval(s string) (Approval, error) {
	switch Approval(s) {
	case "", ApprovalHuman:
		return ApprovalHuman, nil
	case ApprovalAuto:
		return ApprovalAuto, nil
	}
	return "", fmt.Errorf("drafts approval %q: use %q or %q", s, ApprovalHuman, ApprovalAuto)
}

// Draft is one drafted ticket. ID names it within its intake; DependsOn
// names other drafts by id, or tickets already in the tracker by key;
// Reasons says, for any of DependsOn, what it runs through. Clauses are the
// requirement clause ids it carries. Description is the rest of the ticket
// in Markdown, as drafting wrote it or a person edited it. Ticket and URL
// are set once it is created; Problem says why a created ticket is held.
type Draft struct {
	ID          string            `json:"id"`
	Summary     string            `json:"title"`
	Kind        string            `json:"kind,omitempty"`
	Repo        string            `json:"repo,omitempty"`
	Size        string            `json:"size,omitempty"`
	Description string            `json:"description,omitempty"`
	Criteria    []string          `json:"criteria"`
	DependsOn   []string          `json:"depends_on,omitempty"`
	Reasons     map[string]string `json:"reasons,omitempty"`
	Clauses     []string          `json:"clauses"`
	State       State             `json:"state"`
	Ticket      string            `json:"ticket,omitempty"`
	URL         string            `json:"url,omitempty"`
	Problem     string            `json:"problem,omitempty"`
}

// inTracker reports whether d already has a ticket.
func (d Draft) inTracker() bool { return d.State == StateCreated || d.State == StateHeld }

// Check refuses drafts that are not whole tickets: no id, title, criteria
// or clauses, or an id used twice. Each error wraps ErrBadEdit.
func Check(ds []Draft) error {
	if len(ds) == 0 {
		return fmt.Errorf("%w: no drafts", ErrBadEdit)
	}
	seen := map[string]bool{}
	for i, d := range ds {
		var missing []string
		for _, f := range []struct{ name, v string }{{"id", d.ID}, {"title", d.Summary}} {
			if strings.TrimSpace(f.v) == "" {
				missing = append(missing, f.name)
			}
		}
		if len(d.Criteria) == 0 {
			missing = append(missing, "criteria")
		}
		if len(d.Clauses) == 0 {
			missing = append(missing, "clauses it carries")
		}
		if len(missing) > 0 {
			return fmt.Errorf("%w: draft %d (%s) has no %s", ErrBadEdit, i+1, d.ID, strings.Join(missing, ", "))
		}
		if seen[d.ID] {
			return fmt.Errorf("%w: draft id %s is used twice", ErrBadEdit, d.ID)
		}
		seen[d.ID] = true
	}
	return nil
}

// Arrive sets the state newly drafted tickets start in under the setting:
// waiting for a person, or approved.
func Arrive(ds []Draft, a Approval) []Draft {
	out := slices.Clone(ds)
	for i := range out {
		out[i].State = StateDraft
		if a == ApprovalAuto {
			out[i].State = StateApproved
		}
	}
	return out
}

// Approve marks d approved. A dropped draft may be approved after all; one
// already in the tracker may not.
func Approve(d *Draft) error {
	if d.inTracker() {
		return fmt.Errorf("approve %s: %w as %s", d.ID, ErrInTracker, d.Ticket)
	}
	d.State = StateApproved
	return nil
}

// Drop marks d dropped, so it is never created.
func Drop(d *Draft) error {
	if d.inTracker() {
		return fmt.Errorf("drop %s: %w as %s; close it there", d.ID, ErrInTracker, d.Ticket)
	}
	d.State = StateDropped
	return nil
}

// Edit replaces d's summary and criteria, and its description unless
// description is nil; a blank one clears it. An edited draft waits for
// approval again, so nobody approves wording they have not seen.
func Edit(d *Draft, summary string, criteria []string, description *string) error {
	if d.inTracker() {
		return fmt.Errorf("edit %s: %w as %s; edit it there", d.ID, ErrInTracker, d.Ticket)
	}
	summary = strings.TrimSpace(summary)
	var cs []string
	for _, c := range criteria {
		if c = strings.TrimSpace(c); c != "" {
			cs = append(cs, c)
		}
	}
	if summary == "" || strings.ContainsAny(summary, "\r\n") {
		return fmt.Errorf("edit %s: %w: the title must be one non-blank line", d.ID, ErrBadEdit)
	}
	if len(cs) == 0 {
		return fmt.Errorf("edit %s: %w: give at least one criterion", d.ID, ErrBadEdit)
	}
	d.Summary, d.Criteria, d.State = summary, cs, StateDraft
	if description != nil {
		d.Description = strings.TrimSpace(*description)
	}
	return nil
}

// Unlink removes the drafts named from those d depends on, each with its
// reason, such as one that was dropped. Naming one d does not depend on
// changes nothing.
func Unlink(d *Draft, from []string) error {
	if len(from) == 0 {
		return nil
	}
	if d.inTracker() {
		return fmt.Errorf("edit %s: %w as %s; edit it there", d.ID, ErrInTracker, d.Ticket)
	}
	for _, id := range from {
		if !slices.Contains(d.DependsOn, id) {
			return fmt.Errorf("edit %s: %w: it does not depend on %s", d.ID, ErrBadEdit, id)
		}
	}
	gone := func(id string) bool { return slices.Contains(from, id) }
	d.DependsOn = slices.DeleteFunc(slices.Clone(d.DependsOn), gone)
	d.Reasons = maps.Clone(d.Reasons)
	maps.DeleteFunc(d.Reasons, func(id, _ string) bool { return gone(id) })
	return nil
}

var (
	// ErrInTracker is a decision on a draft whose ticket already exists.
	ErrInTracker = errors.New("already in the tracker")
	// ErrBadEdit is an edit leaving a draft with no title or criteria.
	ErrBadEdit = errors.New("not a whole draft")
	// ErrNotReady is creation asked for while the drafts cannot be created
	// as they stand: one waits for a person, none is approved, or their
	// dependencies do not hold.
	ErrNotReady = errors.New("drafts cannot be created yet")
	// ErrUndecided is the ErrNotReady of a draft still waiting for a person.
	ErrUndecided = fmt.Errorf("drafts wait for approval: %w", ErrNotReady)
)

// Undecided lists the ids of drafts still waiting for a person.
func Undecided(ds []Draft) []string {
	var out []string
	for _, d := range ds {
		if d.State == StateDraft {
			out = append(out, d.ID)
		}
	}
	return out
}

// Held lists the drafts whose tickets were created but read back wrong.
func Held(ds []Draft) []Draft {
	var out []Draft
	for _, d := range ds {
		if d.State == StateHeld {
			out = append(out, d)
		}
	}
	return out
}

// Keys maps each clause to the tracker keys of the tickets carrying it, so
// the ledger can link a clause to its tickets.
func Keys(ds []Draft) map[string][]string {
	out := map[string][]string{}
	for _, d := range ds {
		if d.Ticket == "" {
			continue
		}
		for _, c := range d.Clauses {
			out[c] = append(out[c], d.Ticket)
		}
	}
	return out
}
