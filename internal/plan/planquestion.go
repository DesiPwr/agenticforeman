package plan

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// The options of a planning question: the architect places the ticket
// again with the person's answer in its brief, or it stays out of the run.
const (
	PlanAgainOption = "Plan it again, with my answer in the architect's brief"
	LeaveOutOption  = "Leave it out of the run"
)

// planQuestionOptions are a planning question's options, in order.
var planQuestionOptions = []string{PlanAgainOption, LeaveOutOption}

// fileQuestion files a question the architect could not decide on key, a
// ticket planning holds for it, as a decision for a person: it reaches the
// inbox, Home and the epic's page as every decision does, and its answer
// has the architect place the ticket again. Before, it was an
// ask_human event nothing showed.
func (a *Architect) fileQuestion(ctx context.Context, key, text string) error {
	_, err := decision.File(ctx, a.rec, store.PersonDecision{RunID: a.cfg.RunID, Asker: hub.RoleArchitect,
		Question: text, Title: fmt.Sprintf("How should afm plan %s?", key), Tickets: []string{key}, Hold: []string{key},
		Options: slices.Clone(planQuestionOptions), Recommended: 1,
		Reason: "the architect places it again with your answer; say in the note what it should know, such as which surfaces it changes"})
	if err != nil {
		return fmt.Errorf("file a question on %s: %w", key, err)
	}
	return nil
}

// HeldQuestionTicket is the ticket d holds, when d is a planning question:
// one the architect filed while placing or classifying one ticket.
func HeldQuestionTicket(d store.PersonDecision) (string, bool) {
	if d.Asker != hub.RoleArchitect || len(d.Hold) != 1 || !slices.Equal(d.Options, planQuestionOptions) {
		return "", false
	}
	return d.Hold[0], true
}

// PlansAgain reports whether answered planning question d asks the
// architect to place its ticket again.
func PlansAgain(d store.PersonDecision) bool {
	return d.State == store.PersonDecisionAnswered && d.Answer == 1
}

// AnswerBrief is what the architect is told of a person's answer to a
// planning question, for the ticket's brief.
func AnswerBrief(d store.PersonDecision) string {
	text := fmt.Sprintf("A person answered the planning question on it (decision %d, by %s): %s",
		d.ID, d.AnsweredBy, strings.TrimRight(d.Question, " "))
	if d.Note != "" {
		text += "\nTheir answer: " + d.Note
	}
	return text
}

// Unhold is pl without key's held entry.
func Unhold(pl Plan, key string) Plan {
	out := pl
	out.HeldTickets = slices.DeleteFunc(slices.Clone(pl.HeldTickets), func(h HeldTicket) bool { return h.Key == key })
	return out
}

// WithoutHeld is p with key off its held list, and whether p held it.
func (p Plan) WithoutHeld(key string) (Plan, bool) {
	if _, held := p.Held(key); !held {
		return p, false
	}
	return Unhold(p, key), true
}

// Replan places t, a ticket pl holds for a person or one not in it at all,
// as Join does: its held entry goes, and the architect places and
// classifies it again, with note, when set, in its brief. It is planned,
// or held again with a new question. One pl holds on the reference repo
// check has the check run again first (recheckReferences).
func (p *Planner) Replan(ctx context.Context, pl Plan, t Ticket, note string) (Plan, error) {
	// The check reads the ticket's own text, not the note.
	recheck := pl.HeldOnReference(t.Key)
	own := t
	if note != "" {
		t.Description = strings.TrimSpace(t.Description + "\n\n" + note)
	}
	if recheck {
		if h, held := p.referencesHold(ctx, own); held {
			return p.joinHeld(ctx, Unhold(pl, t.Key), h)
		}
	}
	return p.Join(ctx, Unhold(pl, t.Key), t)
}
