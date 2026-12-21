package plan

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// RequestNote is a ticket request a person applied with a note, for the
// architect to read into edits: the decision with its note, the criterion
// the request moves off Source to MoveTo, the clauses the request says it
// carries, every clause Source carries (its Requirements section and
// afm's ledger), and the tickets as the tracker has them.
type RequestNote struct {
	Decision  store.PersonDecision
	Source    string
	Criterion string
	MoveTo    []string
	Clauses   []string
	Carried   []string
	Tickets   []Ticket
}

// RequestEdits is how a note applies a ticket request: the edits to each
// ticket, or Cannot, saying why the note cannot be applied as the request
// stands, which puts the decision back to its person.
type RequestEdits struct {
	Edits  []TicketEdit `json:"edits"`
	Cannot string       `json:"cannot,omitempty"`
	Reason string       `json:"reason"`
}

// TicketEdit is one ticket's part of applying a request: criteria it
// loses and gains, word for word, and requirement clauses it gains and
// loses.
type TicketEdit struct {
	Ticket        string   `json:"ticket"`
	Remove        []string `json:"remove,omitempty"`
	Add           []string `json:"add,omitempty"`
	AddClauses    []string `json:"add_clauses,omitempty"`
	RemoveClauses []string `json:"remove_clauses,omitempty"`
}

// undecidedNote puts the decision back when the architect gave no usable
// edits in two turns: afm never guesses what a person's note meant.
const undecidedNote = "the architect could not read the note into edits in two turns"

const requestNoteFormat = `{"edits": [{"ticket": "<key>", "remove": ["<criterion, word for word>"], "add": ["<criterion>"],
  "add_clauses": ["<clause id>"], "remove_clauses": ["<clause id>"]}],
 "reason": "<one or two sentences>"}
or, when the note cannot be applied to this request as it stands:
{"edits": [], "cannot": "<why, for the person>", "reason": "<one sentence>"}
List one edit per ticket that changes, each a ticket the request names. Only the source loses criteria, and only the criterion the request moves; ` +
	`its half that stays goes back on it in add. Clauses are only those the source carries: targets gain them in add_clauses, the source loses in remove_clauses those no criterion left on it carries.`

// ApplyRequestNote has the architect read, in a fresh turn, how a
// person's note applies a ticket request: which part of its criterion
// moves to which ticket, what stays, and the clauses each part carries.
// A reply afm could not carry out is asked again; two leave it Cannot.
func (a *Architect) ApplyRequestNote(ctx context.Context, n RequestNote) (RequestEdits, error) {
	d := n.Decision
	question := fmt.Sprintf("Apply decision %d's note to %s's ticket request", d.ID, n.Source)
	tickets := slices.Concat([]string{n.Source}, n.MoveTo)
	var out RequestEdits
	_, err := a.broker(ctx, ask{kind: store.DecisionPerson, question: question, body: requestNoteBody(question, n), format: requestNoteFormat, tickets: tickets}, "",
		func(_ context.Context, text string) (Ruling, bool, error) {
			var got RequestEdits
			if err := decodeStrict(text, &got); err != nil {
				return Ruling{}, false, fmt.Errorf("%w: %w", errUnusable, err)
			}
			if err := CheckRequestEdits(got, n); err != nil {
				return Ruling{}, false, fmt.Errorf("%w: %w", errUnusable, err)
			}
			out = got
			return Ruling{Decision: RulingApplied, Reason: cmp.Or(got.Cannot, got.Reason)}, true, nil
		},
		func(context.Context) (Ruling, error) {
			out = RequestEdits{Cannot: undecidedNote}
			return Ruling{Decision: RulingApplied, Reason: undecidedNote, ByConductor: true}, nil
		})
	if err != nil {
		return RequestEdits{}, err
	}
	return out, nil
}

func requestNoteBody(question string, n RequestNote) string {
	d := n.Decision
	var b strings.Builder
	b.WriteString(question + "\n")
	fmt.Fprintf(&b, "\n%s's builder asked to move the criterion %q from %s to %s.\n", n.Source, n.Criterion, n.Source, strings.Join(n.MoveTo, ", "))
	if len(n.Clauses) > 0 {
		fmt.Fprintf(&b, "It says the criterion carries the requirement clauses %s.\n", strings.Join(n.Clauses, ", "))
	}
	fmt.Fprintf(&b, "%s carries the clauses: %s.\n", n.Source, cmp.Or(strings.Join(n.Carried, ", "), "none afm knows of"))
	if d.Answer >= 1 && d.Answer <= len(d.Options) {
		fmt.Fprintf(&b, "\n%s chose option %d: %s\n", d.AnsweredBy, d.Answer, d.Options[d.Answer-1])
	}
	fmt.Fprintf(&b, "Their note: %s\n", d.Note)
	b.WriteString("\nWrite the edits that apply the answer as the note says. When the note narrows the move, split the criterion's text " +
		"between the source and its target as the note says, and give each part the clauses it carries. When the note asks for something " +
		"this request cannot do, say so in cannot: the person is asked again.\n")
	b.WriteString("\nThe tickets:\n")
	for _, t := range n.Tickets {
		fmt.Fprintf(&b, "\n## %s: %s\n%s\n", t.Key, t.Title, t.Description)
	}
	return b.String()
}

// CheckRequestEdits refuses edits afm could not carry out within the
// request a person answered: a ticket it does not name, a criterion off
// anything but the source's moved one, a clause the source does not
// carry, or a clause taken off a target. Cannot needs a reason for the
// person; edits need at least one.
func CheckRequestEdits(got RequestEdits, n RequestNote) error {
	if strings.TrimSpace(got.Cannot) != "" {
		return nil
	}
	if len(got.Edits) == 0 {
		return errors.New("the reply gives no edits and does not say why it cannot")
	}
	for _, e := range got.Edits {
		if err := checkTicketEdit(e, n); err != nil {
			return err
		}
	}
	return nil
}

func checkTicketEdit(e TicketEdit, n RequestNote) error {
	source := e.Ticket == n.Source
	if !source && !slices.Contains(n.MoveTo, e.Ticket) {
		return fmt.Errorf("%s is not a ticket the request names", e.Ticket)
	}
	for _, r := range e.Remove {
		if !source || !tracker.SameCriterion(r, n.Criterion) {
			return fmt.Errorf("%s may not lose %q: only %s loses the criterion it moves", e.Ticket, r, n.Source)
		}
	}
	if !source && len(e.RemoveClauses) > 0 {
		return fmt.Errorf("%s may not lose clauses: only %s does", e.Ticket, n.Source)
	}
	carried := slices.Concat(n.Carried, n.Clauses)
	for _, c := range slices.Concat(e.AddClauses, e.RemoveClauses) {
		if !slices.Contains(carried, c) {
			return fmt.Errorf("clause %s is not one %s carries", c, n.Source)
		}
	}
	return nil
}
