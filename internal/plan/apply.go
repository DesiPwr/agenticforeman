package plan

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// Apply is a decision a person answered, for the architect to apply: the
// tickets it affects as the tracker has them, and the frozen contracts of
// the surfaces those tickets produce or consume.
type Apply struct {
	Decision  store.PersonDecision
	Tickets   []Ticket
	Contracts []store.ContractVersion
}

// Applied is how the architect applies a decision: each affected ticket
// whose criteria change, with its whole new criteria list, and each
// contract that gets a next version, with what changes. The conductor
// carries it out. ByConductor is set when the architect did not say, so
// nothing is rewritten and the held tickets resume with the answer alone.
type Applied struct {
	Criteria  []Rewrite     `json:"criteria"`
	Contracts []NextVersion `json:"contracts"`
	// Park are the held tickets the answer parks out of this run, such as
	// one to rebuild once an input it needs exists: they stay held, not
	// resumed, until a person brings them back.
	Park []string `json:"park,omitempty"`
	// Order are the tickets the answer holds until another merges. afm
	// writes each as a tracker blocks link, so the tracker, not afm's
	// store, keeps the order every later plan reads. A held
	// ticket ordered is never parked: it resumes and waits, blocked, until
	// the other merges in whichever run builds it.
	Order       []Order `json:"order,omitempty"`
	Reason      string  `json:"reason"`
	ByConductor bool    `json:"-"`
}

// Order is a ticket the answer holds until After merges: After blocks it.
type Order struct {
	Ticket string `json:"ticket"`
	After  string `json:"after"`
}

// Rewrite is a ticket's new Acceptance criteria, a Markdown list.
type Rewrite struct {
	Ticket   string `json:"ticket"`
	Criteria string `json:"criteria"`
}

// NextVersion is a frozen contract the answer changes, and how.
type NextVersion struct {
	Surface string `json:"surface"`
	Change  string `json:"change"`
}

// RulingApplied is the ruling recorded for a decision the architect
// applied.
const RulingApplied = "applied"

const undecidedApply = "the architect did not say how to apply it in two turns, so no criteria or contract changed; " +
	"the tickets held for it resume with the answer as their instruction"

const applyFormat = `{"criteria": [{"ticket": "<key>", "criteria": "* <criterion>\n* <criterion>"}],
 "contracts": [{"surface": "<name>", "change": "<what the next version adds or changes>"}],
 "park": ["<key>"],
 "order": [{"ticket": "<key>", "after": "<key>"}],
 "reason": "<one or two sentences>"}
List only the tickets whose criteria the answer changes, each with its whole new criteria list: keep every criterion the answer does not change, word for word. List only the contracts above that the answer changes. ` +
	`In park list only the held tickets the answer parks out of this run, such as one to build later once an input it needs exists: they stay held until a person brings them back, while every other held ticket resumes with the answer. ` +
	`In order list each ticket the answer holds until another merges: "hold A until B merges" is {"ticket": "A", "after": "B"}, and afm links B as blocking A in the tracker; A resumes on its own once B merges, in whichever run builds B. ` +
	`A ticket held until another merges goes in order, never in park. Any list may be empty.`

// DecideApply has the architect say, in a fresh turn, how a person's
// answer changes the affected tickets' criteria and the contracts they
// share. A reply naming a ticket or contract it was not shown, or criteria
// that are not a list, is asked again; two such replies leave the criteria
// and contracts as they are.
func (a *Architect) DecideApply(ctx context.Context, ap Apply) (Applied, error) {
	d := ap.Decision
	question := fmt.Sprintf("Apply decision %d: %s", d.ID, d.Question)
	var out Applied
	_, err := a.broker(ctx, ask{kind: store.DecisionPerson, question: question, body: applyBody(question, ap), format: applyFormat, tickets: d.Tickets}, "",
		func(_ context.Context, text string) (Ruling, bool, error) {
			got, err := readApplied(text, ap)
			if err != nil {
				return Ruling{}, false, err
			}
			out = got
			return Ruling{Decision: RulingApplied, Reason: got.Reason}, true, nil
		},
		func(context.Context) (Ruling, error) {
			out = Applied{Reason: undecidedApply, ByConductor: true}
			return Ruling{Decision: RulingApplied, Reason: undecidedApply, ByConductor: true}, nil
		})
	if err != nil {
		return Applied{}, err
	}
	return out, nil
}

func applyBody(question string, ap Apply) string {
	d := ap.Decision
	var b strings.Builder
	b.WriteString(question + "\n")
	fmt.Fprintf(&b, "\nA person answered decision %d. %s chose option %d: %s\n", d.ID, d.AnsweredBy, d.Answer, d.Options[d.Answer-1])
	if d.Note != "" {
		fmt.Fprintf(&b, "Their note: %s\n", d.Note)
	}
	fmt.Fprintf(&b, "The %s asked it because: %s\n", d.Asker, d.Reason)
	b.WriteString("\nRewrite the criteria of each affected ticket the answer changes, and keep every criterion the answer does not change. " +
		"Name each frozen contract the answer changes: afm gives it its next version.\n")
	b.WriteString("\nThe tickets it affects:\n")
	for _, t := range ap.Tickets {
		fmt.Fprintf(&b, "\n## %s: %s\n%s\n", t.Key, t.Title, t.Description)
	}
	b.WriteString("\nThe frozen contracts they share:\n")
	for _, cv := range ap.Contracts {
		fmt.Fprintf(&b, "\n## %s v%d\n%s\n", cv.Surface, cv.Version, cv.Body)
	}
	none(&b, len(ap.Contracts))
	return b.String()
}

// readApplied reads the reply, refusing what the conductor could not carry
// out.
func readApplied(text string, ap Apply) (Applied, error) {
	var got Applied
	if err := decodeStrict(text, &got); err != nil {
		return Applied{}, fmt.Errorf("%w: %w", errUnusable, err)
	}
	if err := checkApplied(got, ap); err != nil {
		return Applied{}, fmt.Errorf("%w: %w", errUnusable, err)
	}
	return got, nil
}

func checkApplied(got Applied, ap Apply) error {
	if strings.TrimSpace(got.Reason) == "" {
		return errors.New("the reply gives no reason")
	}
	for _, r := range got.Criteria {
		if !slices.Contains(ap.Decision.Tickets, r.Ticket) {
			return fmt.Errorf("%s is not a ticket decision %d affects", r.Ticket, ap.Decision.ID)
		}
		if !tracker.HasCriteria("## Acceptance criteria\n\n" + r.Criteria) {
			return fmt.Errorf("the criteria for %s are not a Markdown list", r.Ticket)
		}
	}
	for _, key := range got.Park {
		if !slices.Contains(ap.Decision.Hold, key) {
			return fmt.Errorf("%s is not a ticket decision %d holds, so it cannot be parked", key, ap.Decision.ID)
		}
	}
	for _, o := range got.Order {
		if err := checkOrder(o, ap.Decision); err != nil {
			return err
		}
		// A ticket held until another merges waits; a park would leave it
		// for a person.
		if slices.Contains(got.Park, o.Ticket) {
			return fmt.Errorf("%s is both parked and ordered: a ticket held until another merges only waits", o.Ticket)
		}
	}
	return checkContracts(got.Contracts, ap.Contracts)
}

// checkContracts refuses a next version of a contract not shown, or one
// that changes nothing.
func checkContracts(next []NextVersion, shown []store.ContractVersion) error {
	for _, c := range next {
		if !slices.ContainsFunc(shown, func(cv store.ContractVersion) bool { return cv.Surface == c.Surface }) {
			return fmt.Errorf("%s is not one of the contracts shown", c.Surface)
		}
		if strings.TrimSpace(c.Change) == "" {
			return fmt.Errorf("the change to %s is empty", c.Surface)
		}
	}
	return nil
}

// checkOrder refuses an order afm could not write as a link: of a ticket
// the decision does not affect, of a ticket after itself, or after a ticket
// that neither the decision affects nor its answer names.
func checkOrder(o Order, d store.PersonDecision) error {
	switch {
	case !slices.Contains(d.Tickets, o.Ticket):
		return fmt.Errorf("%s is not a ticket decision %d affects, so it cannot be ordered", o.Ticket, d.ID)
	case o.After == o.Ticket:
		return fmt.Errorf("%s cannot wait for itself", o.Ticket)
	case slices.Contains(d.Tickets, o.After):
		return nil
	}
	answer := d.Note
	if d.Answer >= 1 && d.Answer <= len(d.Options) {
		answer = d.Options[d.Answer-1] + " " + d.Note
	}
	if !namesKey(answer, o.After) {
		return fmt.Errorf("%s is neither a ticket decision %d affects nor one its answer names", o.After, d.ID)
	}
	return nil
}

// AnswerOrders is d's answer read for a wait on another ticket's merge, by
// the conductor rather than the architect: an answer such as "resume
// DEV-1 only after DEV-2's leak fix merges" holds each ticket d holds,
// other than DEV-2, until DEV-2 merges. Without this, an answer naming that
// wait would go unacted on.
func AnswerOrders(d store.PersonDecision) []Order {
	text := d.Note
	if d.Answer >= 1 && d.Answer <= len(d.Options) {
		text = d.Options[d.Answer-1] + "\n" + d.Note
	}
	var out []Order
	for _, m := range mergeWait.FindAllStringSubmatch(text, -1) {
		for _, key := range d.Hold {
			o := Order{Ticket: key, After: m[1]}
			if key != m[1] && !slices.Contains(out, o) {
				out = append(out, o)
			}
		}
	}
	return out
}

// mergeWait finds "after DEV-2 ... merges": a ticket key after "after",
// "until" or "once", then a merge in the same clause.
var mergeWait = regexp.MustCompile(`\b(?i:after|until|once)\s+([A-Z][A-Z0-9]*-\d+)\b[^;\n]{0,120}?\b(?i:merge[ds]?)\b`)

// namesKey reports whether text names key as a whole word, so DEV-20 is
// not found in DEV-200.
func namesKey(text, key string) bool {
	return regexp.MustCompile(`(^|[^A-Za-z0-9-])` + regexp.QuoteMeta(key) + `($|[^A-Za-z0-9])`).MatchString(text)
}
