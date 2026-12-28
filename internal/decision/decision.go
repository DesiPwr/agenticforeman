// Package decision is how a decision the architect or the DB agent cannot
// make reaches a person and comes back: filed with its options, held tickets
// waiting on it, mirrored to the tracker as a question ticket, and answered
// once, in afm or in the tracker.
package decision

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// ErrNoSuchOption is returned, wrapped, when an answer names none of a
// decision's options.
var ErrNoSuchOption = errors.New("names none of the options")

// Events a decision writes, each under Subject(id).
const (
	EventFiled    = "decision_filed"
	EventAnswered = "decision_answered"
)

// ViaAfm is how an answer given through afm's API is recorded; one read
// from the tracker is recorded as "tracker <key>".
const ViaAfm = "afm"

// AskerIntake asks an intake review's questions. They belong to no run.
const AskerIntake = "intake-review"

// AskerAfm asks the decisions afm itself applies, such as how to repair a
// base its merge turned red. A run's architect never applies them.
const AskerAfm = "afm"

// Subject is the event subject of decision id.
func Subject(id int64) string { return fmt.Sprintf("decision-%d", id) }

// Store is what deciding needs of the store. *store.Store is one.
type Store interface {
	FilePersonDecision(ctx context.Context, d store.PersonDecision) (store.PersonDecision, error)
	PersonDecisionByID(ctx context.Context, id int64) (store.PersonDecision, error)
	AnswerPersonDecision(ctx context.Context, id int64, option int, note, by string) (store.PersonDecision, error)
	AppendEvent(ctx context.Context, e store.Event) (store.Event, error)
	SendMessage(ctx context.Context, m store.Message) (store.Message, error)
	RecordDecision(ctx context.Context, d store.Decision) (store.Decision, error)
}

// eventBody is what both events carry; the answer's fields are empty in a
// decision_filed event.
type eventBody struct {
	ID          int64    `json:"id"`
	Asker       string   `json:"asker"`
	Question    string   `json:"question"`
	Tickets     []string `json:"tickets"`
	Hold        []string `json:"hold"`
	Options     []string `json:"options"`
	Recommended int      `json:"recommended"`
	Reason      string   `json:"reason"`
	Answer      int      `json:"answer,omitempty"`
	Chosen      string   `json:"chosen,omitempty"`
	Note        string   `json:"note,omitempty"`
	By          string   `json:"by,omitempty"`
	Via         string   `json:"via,omitempty"`
}

func bodyOf(d store.PersonDecision, via string) eventBody {
	b := eventBody{ID: d.ID, Asker: d.Asker, Question: d.Question, Tickets: d.Tickets, Hold: d.Hold,
		Options: d.Options, Recommended: d.Recommended, Reason: d.Reason}
	if d.State == store.PersonDecisionAnswered {
		b.Answer, b.Chosen, b.Note, b.By, b.Via = d.Answer, d.Options[d.Answer-1], d.Note, d.AnsweredBy, via
	}
	return b
}

func appendEvent(ctx context.Context, st Store, kind string, d store.PersonDecision, via string) error {
	// Events are a run's; an intake's question has none to record them in,
	// and keeps its answer on itself.
	if d.RunID == 0 {
		return nil
	}
	body, err := json.Marshal(bodyOf(d, via))
	if err != nil {
		return fmt.Errorf("encode %s event: %w", kind, err)
	}
	_, err = st.AppendEvent(ctx, store.Event{RunID: d.RunID, Kind: kind, Subject: Subject(d.ID), Body: string(body)})
	return err //nolint:wrapcheck // store errors say what failed
}

// File stores a new decision for a person and records it as an event.
func File(ctx context.Context, st Store, d store.PersonDecision) (store.PersonDecision, error) {
	d, err := st.FilePersonDecision(ctx, d)
	if err != nil {
		return store.PersonDecision{}, err //nolint:wrapcheck // store errors say what failed
	}
	return d, appendEvent(ctx, st, EventFiled, d, "")
}

// Answer records a person's choice: choice names an option by its number or
// its text. The first answer stands; a second is refused with an error
// wrapping store.ErrClosed. The asker is told, and the answer is kept with
// the architect's decisions so later agents read it rather than ask again.
func Answer(ctx context.Context, st Store, id int64, choice, note, by, via string) (store.PersonDecision, error) {
	d, err := st.PersonDecisionByID(ctx, id)
	if err != nil {
		return store.PersonDecision{}, err //nolint:wrapcheck // store errors say what failed
	}
	option, rest, ok := tracker.AnswerOption(tracker.AnswerPrefix+" "+choice, d.Options)
	if !ok {
		return store.PersonDecision{}, fmt.Errorf("decision %d: %q %w (1 to %d)", id, choice, ErrNoSuchOption, len(d.Options))
	}
	note = strings.TrimSpace(strings.Join(slices.DeleteFunc([]string{rest, note}, func(s string) bool { return s == "" }), " "))
	d, err = st.AnswerPersonDecision(ctx, id, option, note, by)
	if err != nil {
		return store.PersonDecision{}, err //nolint:wrapcheck // as above
	}
	if err := appendEvent(ctx, st, EventAnswered, d, via); err != nil {
		return d, err
	}
	return d, tell(ctx, st, d)
}

// tell sends the asker the answer and keeps it as a decision of the run.
// An intake review's question has no run and no agent waiting: drafting
// reads the answer from the question itself.
func tell(ctx context.Context, st Store, d store.PersonDecision) error {
	if d.RunID == 0 {
		return nil
	}
	chosen := d.Options[d.Answer-1]
	msg := fmt.Sprintf("Decision %d (%s) was answered by %s: option %d, %s.", d.ID, d.Question, d.AnsweredBy, d.Answer, chosen)
	if d.Note != "" {
		msg += " Note: " + d.Note
	}
	if len(d.Hold) > 0 {
		msg += fmt.Sprintf(" %s no longer wait for it.", strings.Join(d.Hold, ", "))
	}
	if _, err := st.SendMessage(ctx, store.Message{RunID: d.RunID, From: "operator", To: d.Asker, Kind: store.KindInfo, Body: msg}); err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	_, err := st.RecordDecision(ctx, store.Decision{RunID: d.RunID, Kind: store.DecisionPerson, Question: d.Question,
		Answer: chosen, Reason: cmp.Or(d.Note, "answered by "+d.AnsweredBy), Tickets: d.Tickets})
	return err //nolint:wrapcheck // as above
}

// Holding is the decision among ds that holds ticket key, if any: one open,
// or answered and not yet applied, as the caller lists them.
func Holding(ds []store.PersonDecision, key string) (store.PersonDecision, bool) {
	i := slices.IndexFunc(ds, func(d store.PersonDecision) bool {
		return d.AppliedAt.IsZero() && slices.Contains(d.Hold, key)
	})
	if i < 0 {
		return store.PersonDecision{}, false
	}
	return ds[i], true
}

// WaitingForYou begins what a ticket held for an open decision waits for,
// and is what the run board shows of a run left waiting for one.
const WaitingForYou = "waiting for your decision"

// Waits says what a ticket held for d waits for, as status and the inbox
// show it.
func Waits(d store.PersonDecision) string {
	if d.State == store.PersonDecisionAnswered {
		return fmt.Sprintf("waits for decision %d, answered by %s, to be applied", d.ID, d.AnsweredBy)
	}
	// A question may carry a report under its first paragraph, which is
	// read on the item itself rather than on every line that waits for it.
	asked, _, _ := strings.Cut(d.Question, "\n\n")
	return fmt.Sprintf("%s %d: %s (afm decide %d <option>)", WaitingForYou, d.ID, strings.TrimRight(asked, "?. "), d.ID)
}

// TrackerStore is what the tracker side needs of the store. *store.Store
// is one.
type TrackerStore interface {
	Store
	SetPersonDecisionTicket(ctx context.Context, id int64, key, url, because string) error
	SetPersonDecisionTrackerAnswer(ctx context.Context, id int64, answer, by string) error
	FailPersonDecisionFiling(ctx context.Context, id int64, msg string, retryAt time.Time) error
	NotePersonDecisionTracker(ctx context.Context, id int64, note string) error
	ListKindEvents(ctx context.Context, runID int64, kinds ...string) ([]store.Event, error)
}

// Filer files question tickets. Every tracker is one.
type Filer interface {
	FileQuestion(ctx context.Context, q tracker.Question) (tracker.Ticket, error)
	Link(ctx context.Context, from, to string, kind tracker.LinkKind) error
}

// Why a decision's question ticket was filed, as the decision keeps it.
const (
	// BecauseAsked: a person asked it in the tracker (afm decide ask).
	BecauseAsked = "asked"
	// BecauseProductOwner: it names the requirement it would change, and
	// only the product owner can decide it.
	BecauseProductOwner = "product-owner"
	// BecauseKind: the pack's [decisions] in_tracker lists its kind.
	BecauseKind = "kind"
	// BecauseIntake: the pack files intake review's questions there.
	BecauseIntake = "intake"
)

// ProductOwnerOnly reports whether d names the requirement it would change
// and that only the product owner can decide it, which files it in the
// tracker without a person asking.
func ProductOwnerOnly(d store.PersonDecision) bool {
	return d.OnlyProductOwner && d.Requirement.Complete()
}

// ForTracker are the decisions among ds a run files in the tracker, not
// filed yet: those only the product owner can decide, and the others of
// one of kinds, which the pack lists (none by default). Every other
// decision stays in the operator's inbox, as does one with no one-line
// question until its asker writes one. A decision with no kind is a
// product one.
func ForTracker(ds []store.PersonDecision, kinds []string) (owner, byKind []store.PersonDecision) {
	for _, d := range ds {
		if _, err := d.OneLine(); err != nil || d.TrackerKey != "" {
			continue
		}
		switch {
		case ProductOwnerOnly(d):
			owner = append(owner, d)
		case slices.Contains(kinds, cmp.Or(d.Kind, store.PersonDecisionProduct)):
			byKind = append(byKind, d)
		}
	}
	return owner, byKind
}

// question is d as a question ticket: its one-line question as the title,
// and the question in full, the requirement it would change and the
// asker's reason as its context, then how to answer it and the marker that
// finds it again.
func question(d store.PersonDecision, q tracker.Query, blocks, title string) tracker.Question {
	why := fmt.Sprintf("The %s asked this about %s. It recommends option %d: %s",
		d.Asker, strings.Join(d.Tickets, ", "), d.Recommended, d.Reason)
	source := fmt.Sprintf("afm run %d, decision %d", d.RunID, d.ID)
	if d.IntakeID != 0 {
		why = intakeContext(d)
		source = fmt.Sprintf("afm intake %d, decision %d", d.IntakeID, d.ID)
	}
	if d.Requirement.Complete() {
		why = fmt.Sprintf("It would change %s.", d.Requirement) + " " + why
	}
	if full := strings.TrimSpace(d.Question); full != title {
		why = full + "\n\n" + why
	}
	return tracker.Question{
		Team: q.Team, Project: q.Project,
		Summary: "Q: " + title,
		Context: why,
		Options: d.Options, Recommended: d.Recommended - 1,
		Source: source,
		Blocks: blocks,
		HowToAnswer: fmt.Sprintf("Answer with a comment starting \"%s\" and the option's number, such as \"%s %d\"; "+
			"a note may follow. Or answer in afm: afm decide %d <option> [note]. The first answer stands.",
			tracker.AnswerPrefix, tracker.AnswerPrefix, d.Recommended, d.ID),
		Marker: Marker(d.ID),
	}
}

// intakeContext is an intake question's context: who owns it, the clauses
// it is about, and that drafting the epic waits for it.
func intakeContext(d store.PersonDecision) string {
	about := "the document as a whole"
	if len(d.Clauses) > 0 {
		about = "clause " + strings.Join(d.Clauses, ", ")
	}
	return fmt.Sprintf("Intake review of %s's requirements asks %s this about %s. Drafting %s's tickets waits for the answer. "+
		"It recommends option %d: %s", strings.Join(d.Tickets, ", "), cmp.Or(d.Owner, "a person"), about,
		strings.Join(d.Tickets, ", "), d.Recommended, d.Reason)
}

// ReadAnswers reads each open decision's question ticket, filed by afm or
// already open and linked by intake review, and records the first comment
// that answers it, by its author or, when the tracker names none, by the
// ticket. The ticket's status does not matter: one moved to Done with an
// answer is answered. An answer that names none of the options is kept for
// a person to pick from, never guessed. A decision answered in afm
// meanwhile keeps that answer.
func ReadAnswers(ctx context.Context, st TrackerStore, tr tracker.CommentLister, open []store.PersonDecision) error {
	var errs []error
	for _, d := range open {
		if d.TrackerKey == "" || d.State != store.PersonDecisionOpen {
			continue
		}
		if err := readOne(ctx, st, tr, d); err != nil {
			errs = append(errs, fmt.Errorf("decision %d: %w", d.ID, err))
		}
	}
	return errors.Join(errs...)
}

// readOne reads d's ticket; a link that cannot be filled does not stop its
// answer being read.
func readOne(ctx context.Context, st TrackerStore, tr tracker.CommentLister, d store.PersonDecision) error {
	return errors.Join(fillURL(ctx, st, tr, d), readComments(ctx, st, tr, d))
}

func readComments(ctx context.Context, st TrackerStore, tr tracker.CommentLister, d store.PersonDecision) error {
	cs, err := tr.Comments(ctx, d.TrackerKey)
	if err != nil {
		return err //nolint:wrapcheck // tracker errors say what failed
	}
	used, err := answersRead(ctx, st, d)
	if err != nil {
		return err
	}
	var unmapped *tracker.Comment
	for _, c := range cs {
		if _, ok := tracker.AnswerText(c.Body); ok {
			unmapped = &c
		}
		option, note, ok := tracker.AnswerOption(c.Body, d.Options)
		if !ok {
			continue
		}
		// One read already, whose answer could not be applied, is not an
		// answer again: it would be tried at every poll for ever.
		if used > 0 {
			used--
			unmapped = nil
			continue
		}
		_, err := Answer(ctx, st, d.ID, strconv.Itoa(option), note, by(c, d), "tracker "+d.TrackerKey)
		if errors.Is(err, store.ErrClosed) {
			return nil
		}
		return err
	}
	if unmapped == nil {
		return nil
	}
	text, _ := tracker.AnswerText(unmapped.Body)
	if text == d.TrackerAnswer && by(*unmapped, d) == d.TrackerAnswerBy {
		return nil
	}
	return st.SetPersonDecisionTrackerAnswer(ctx, d.ID, text, by(*unmapped, d)) //nolint:wrapcheck // store errors say what failed
}

// answersRead counts the answers to d already read from its question
// ticket. An open decision has some only once it was opened again.
func answersRead(ctx context.Context, st TrackerStore, d store.PersonDecision) (int, error) {
	// An intake's question has no run, and is never opened again.
	if d.RunID == 0 {
		return 0, nil
	}
	evs, err := st.ListKindEvents(ctx, d.RunID, EventAnswered)
	if err != nil {
		return 0, fmt.Errorf("read its earlier answers: %w", err)
	}
	n := 0
	for _, e := range evs {
		var b eventBody
		if e.Subject == Subject(d.ID) && json.Unmarshal([]byte(e.Body), &b) == nil && b.Via == "tracker "+d.TrackerKey {
			n++
		}
	}
	return n, nil
}

// by is who wrote c: its author or, when the tracker names none, the ticket.
func by(c tracker.Comment, d store.PersonDecision) string {
	return cmp.Or(c.Author, d.TrackerKey+" in the tracker")
}

// ticketGetter fetches a ticket. Every tracker is one; a CommentLister
// that is not leaves a linked ticket without its link.
type ticketGetter interface {
	Get(ctx context.Context, key string) (tracker.Ticket, error)
}

// fillURL records the link to a ticket intake review named, which afm
// knows only by its key until the tracker is read.
func fillURL(ctx context.Context, st TrackerStore, tr tracker.CommentLister, d store.PersonDecision) error {
	g, ok := tr.(ticketGetter)
	if d.TrackerURL != "" || !ok {
		return nil
	}
	t, err := g.Get(ctx, d.TrackerKey)
	if err != nil {
		return fmt.Errorf("link %s: %w", d.TrackerKey, err)
	}
	if t.URL == "" {
		return nil
	}
	return st.SetPersonDecisionTicket(ctx, d.ID, d.TrackerKey, t.URL, d.TrackerBecause) //nolint:wrapcheck // store errors say what failed
}
