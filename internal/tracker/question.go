package tracker

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// LabelQuestion marks a ticket as a question for a person.
const LabelQuestion = "question"

// Question is a decision that belongs to a person, filed as its own ticket
// that blocks the ticket waiting on the answer, or only relates to it when
// Link says so. One question per ticket.
type Question struct {
	Team    string
	Project string
	Status  string
	// Summary starts "Q:" and ends "?".
	Summary string
	// Context is what the code or document says now.
	Context string
	// Options are the answers afm sees; Recommended indexes the one it would pick.
	Options     []string
	Recommended int
	// Source links to where the question came from.
	Source string
	// Blocks is the key of the ticket that waits for the answer.
	Blocks string
	// Parent, when set, is the key of the ticket the question is filed
	// under, such as the epic whose owner answers it.
	Parent string
	// Link is how the question links to Blocks; empty means LinkBlocks.
	// LinkRelates files a question that never holds the ticket up.
	Link LinkKind
	// HowToAnswer, when set, closes the description: how an answer given
	// on the ticket reaches afm.
	HowToAnswer string
	// Marker, when set, is the description's last line, such as the
	// decision the question asks, so a QuestionFinder finds the ticket
	// again when afm did not keep its key.
	Marker string
}

// MarkerLine is how a question's marker is written in its description.
func MarkerLine(marker string) string { return "afm marker: " + marker }

// Ticket checks the question's shape and writes it as a ticket: context,
// numbered options with one marked recommended, and the source link.
func (q Question) Ticket() (NewTicket, error) {
	if err := q.check(); err != nil {
		return NewTicket{}, fmt.Errorf("question %q: %w", q.Summary, err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "**Context:** %s\n\n**Options we see:**\n\n", strings.TrimSpace(q.Context))
	for i, o := range q.Options {
		mark := ""
		if i == q.Recommended {
			mark = " (recommended)"
		}
		fmt.Fprintf(&b, "%d. %s%s\n", i+1, strings.TrimSpace(o), mark)
	}
	fmt.Fprintf(&b, "\nRaised from: %s", q.Source)
	if q.HowToAnswer != "" {
		fmt.Fprintf(&b, "\n\n%s", q.HowToAnswer)
	}
	if q.Marker != "" {
		fmt.Fprintf(&b, "\n\n%s", MarkerLine(q.Marker))
	}
	return NewTicket{
		Team: q.Team, Project: q.Project, Status: q.Status,
		Title: q.Summary, Description: b.String(), Labels: []string{LabelQuestion},
		Parent: q.Parent,
	}, nil
}

func (q Question) check() error {
	switch {
	case !strings.HasPrefix(q.Summary, "Q:"):
		return errors.New(`summary must start with "Q:"`)
	case !strings.HasSuffix(q.Summary, "?"):
		return errors.New(`summary must end with "?"`)
	case strings.TrimSpace(q.Context) == "":
		return errors.New("no context")
	case len(q.Options) == 0:
		return errors.New("no options")
	case q.Recommended < 0 || q.Recommended >= len(q.Options):
		return fmt.Errorf("recommended option %d is not one of the %d options", q.Recommended+1, len(q.Options))
	case q.Source == "":
		return errors.New("no source link")
	case q.Blocks == "":
		return errors.New("blocks no ticket")
	}
	return nil
}

// creatorLinker is the part of a Tracker FileQuestion needs.
type creatorLinker interface {
	Create(ctx context.Context, nt NewTicket) (Ticket, error)
	Link(ctx context.Context, from, to string, kind LinkKind) error
}

// FileQuestion creates q's ticket and links it to q.Blocks as q.Link says,
// blocking it unless it says otherwise. Adapters
// implement Tracker.FileQuestion with it, so every tracker files questions
// the same way. Both writes are read back by the adapter.
//
// Once the tracker has made the ticket, its key is returned even with an
// error: a ticket that reads back other than asked (wrapping ErrReadBack)
// or whose link failed still exists, and filing it again would make a
// second one (an early version filed about 360).
func FileQuestion(ctx context.Context, t creatorLinker, q Question) (Ticket, error) {
	nt, err := q.Ticket()
	if err != nil {
		return Ticket{}, fmt.Errorf("file question: %w", err)
	}
	created, err := t.Create(ctx, nt)
	if err != nil && (created.Key == "" || !errors.Is(err, ErrReadBack)) {
		return Ticket{}, fmt.Errorf("file question: %w", err)
	}
	var errs []error
	if err != nil {
		errs = append(errs, fmt.Errorf("file question %s: %w", created.Key, err))
	}
	kind := q.Link
	if kind == "" {
		kind = LinkBlocks
	}
	if err := t.Link(ctx, created.Key, q.Blocks, kind); err != nil {
		errs = append(errs, fmt.Errorf("file question %s: %w", created.Key, err))
	}
	return created, errors.Join(errs...)
}

// QuestionFinder finds an open question ticket in q's team and project
// whose description carries marker's line, as Question.Marker writes it. A
// miss wraps ErrNotFound; a tracker that cannot search wraps
// ErrUnsupported. It is apart from Tracker because not every tracker can.
type QuestionFinder interface {
	FindQuestion(ctx context.Context, q Query, marker string) (Ticket, error)
}

// ErrUnsupported is returned, wrapped, when a tracker cannot do what was
// asked, such as an operator's program with no find_question method.
var ErrUnsupported = errors.New("not supported by this tracker")
