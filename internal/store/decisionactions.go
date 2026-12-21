package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// TrackerAction is one tracker change a decision's option makes once it is
// chosen: Criteria moved off From onto the existing ticket To, or onto a
// new ticket titled Title. With no From, Criteria are the new ticket's own.
// From is a ticket the decision holds, so it resumes only once the change
// is made.
type TrackerAction struct {
	Option      int      `json:"option"`
	From        string   `json:"from,omitempty"`
	Criteria    []string `json:"criteria"`
	To          string   `json:"to,omitempty"`
	Title       string   `json:"title,omitempty"`
	Description string   `json:"description,omitempty"`
}

// Files reports whether the action files a new ticket.
func (a TrackerAction) Files() bool {
	return a.Title != ""
}

// ActionsOf are the tracker changes option makes, in the order given.
func (d PersonDecision) ActionsOf(option int) []TrackerAction {
	var out []TrackerAction
	for _, a := range d.Actions {
		if a.Option == option {
			out = append(out, a)
		}
	}
	return out
}

// checkActions reports what is wrong with the decision's tracker actions.
func (d PersonDecision) checkActions() error {
	for i, a := range d.Actions {
		if err := d.checkAction(a); err != nil {
			return fmt.Errorf("tracker action %d: %w", i+1, err)
		}
	}
	return nil
}

func (d PersonDecision) checkAction(a TrackerAction) error {
	switch {
	case a.Option < 1 || a.Option > len(d.Options):
		return fmt.Errorf("option %d is not one of the %d options", a.Option, len(d.Options))
	case len(a.Criteria) == 0 || slices.ContainsFunc(a.Criteria, func(c string) bool { return strings.TrimSpace(c) == "" }):
		return errors.New("the criteria it moves or files are required, none empty")
	case (strings.TrimSpace(a.Title) == "") == (a.To == ""):
		return errors.New("give a title or to: a new ticket's title, or the ticket that carries the criteria")
	case a.To != "" && a.From == "":
		return errors.New("moving criteria to a ticket needs the ticket they move from")
	}
	for _, k := range []string{a.From, a.To} {
		if k != "" && !slices.Contains(d.Tickets, k) {
			return fmt.Errorf("%s is not one of the tickets it affects", k)
		}
	}
	if a.From != "" && !slices.Contains(d.Hold, a.From) {
		return fmt.Errorf("criteria move off %s, so hold it until they have", a.From)
	}
	return nil
}

// actionsColumn is actions as stored: never null.
func actionsColumn(actions []TrackerAction) (string, error) {
	if actions == nil {
		actions = []TrackerAction{}
	}
	b, err := json.Marshal(actions)
	if err != nil {
		return "", fmt.Errorf("encode tracker actions: %w", err)
	}
	return string(b), nil
}

// ReopenPersonDecision puts an answered decision whose answer could not be
// applied back to its person, open again with why, so it holds its tickets
// and is answered afresh. One open, or applied already, is refused with
// ErrClosed.
func (s *Store) ReopenPersonDecision(ctx context.Context, id int64, why string) error {
	what := fmt.Sprintf("reopen decision %d", id)
	err := execOne(ctx, s.db, what,
		`UPDATE person_decisions SET state = ?, answer = 0, note = '', answered_by = '', answered_at = '', apply_error = ?
		 WHERE id = ? AND state = ? AND applied_at = ''`,
		PersonDecisionOpen, why, id, PersonDecisionAnswered)
	if errors.Is(err, ErrNotFound) {
		return fmt.Errorf("%s: open, or applied already: %w", what, ErrClosed)
	}
	return err
}
