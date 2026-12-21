// Package tracker is the contract afm's ticket trackers meet, and the rules
// every tracker shares: where criteria are found, when a ticket is ready, held
// or blocked, and how a question for a person is written.
//
// Adapters live in their own packages: tracker/filetracker for teams with no
// tracker service, linear for Linear, tracker/commandtracker for any other
// tracker through a program the operator names. Each one reads every write back before
// reporting it done, so a write that silently did nothing is an error.
package tracker

import (
	"context"
	"errors"
)

// ErrNotFound is returned, wrapped, when a ticket key matches no ticket.
var ErrNotFound = errors.New("not found")

// ErrReadBack is returned, wrapped, when a write reported success but reading
// it back shows something else.
var ErrReadBack = errors.New("read back does not match")

// ReasonNoCriteria is why a ticket with no findable criteria is held.
const ReasonNoCriteria = "no Acceptance criteria section"

// Tracker fetches tickets and writes to them. Every write is read back before
// it returns nil.
type Tracker interface {
	// ListReady sorts the tickets q matches into ready, blocked and held.
	ListReady(ctx context.Context, q Query) (ReadySet, error)
	// Get fetches one ticket; Criteria(t.Description) gives its criteria.
	Get(ctx context.Context, key string) (Ticket, error)
	// Comment adds a Markdown comment.
	Comment(ctx context.Context, key, body string) error
	// MoveTo moves a ticket to the status named target, choosing the move
	// by where it lands rather than by a transition's name.
	MoveTo(ctx context.Context, key, target string) error
	// Create makes a ticket and returns it as read back. A ticket made
	// but reading back other than asked is returned too, with at least
	// its key, and an error wrapping ErrReadBack: it exists all the same.
	Create(ctx context.Context, nt NewTicket) (Ticket, error)
	// FileQuestion creates a question ticket blocking q.Blocks.
	FileQuestion(ctx context.Context, q Question) (Ticket, error)
	// Link records that from relates to to as kind says. A link already
	// there is left as it is, so nothing is written twice.
	Link(ctx context.Context, from, to string, kind LinkKind) error
}

// StatusLister lists the status names a team's tickets can be in, as
// MoveTo and Query.State take them, in the tracker's own order. A team the
// tracker does not know wraps ErrNotFound. It is apart from Tracker so that
// callers which only build tickets need nothing more; pack checks use it.
type StatusLister interface {
	Statuses(ctx context.Context, team string) ([]string, error)
}

// DescriptionWriter replaces a ticket's description, as when a person's
// decision rewrites its criteria, and reads it back. It is apart from
// Tracker because not every tracker can.
type DescriptionWriter interface {
	SetDescription(ctx context.Context, key, desc string) error
}

// Ticket is a tracker ticket as afm needs it. Priority follows Linear's
// scale: 1 urgent, 2 high, 3 medium, 4 low, 0 none. Status and Labels are
// filled by Get and Create; ListReady leaves them empty, but for a keyed
// query, which fills Status and Project. Parent is the key of the ticket
// this one sits under, such as its epic, "" for none; Get fills it.
// Assignee is the name of who it is assigned to, and Unassigned says the
// tracker reports nobody is; with neither, the tracker did not say. Get and
// FileQuestion fill them.
type Ticket struct {
	ID          string
	Key         string
	Title       string
	URL         string
	Description string
	Priority    int
	Status      string
	Project     string
	Labels      []string
	Parent      string
	Assignee    string
	Unassigned  bool
}

// Query names where tickets are found: a team's project, in one status.
// Keys, when given, are the exact tickets to list instead, whatever project
// or team they are in; Project and Team then only name the run.
type Query struct {
	Team    string
	Project string
	State   string
	Keys    []string
}

// Keyed reports whether q lists picked tickets rather than a project.
func (q Query) Keyed() bool { return len(q.Keys) > 0 }

// NewTicket is a ticket to create. Parent, when set, is the key of the
// ticket it is created under.
type NewTicket struct {
	Team        string
	Project     string
	Status      string
	Title       string
	Description string
	Priority    int
	Labels      []string
	Parent      string
}

// LinkKind is how two tickets relate.
type LinkKind string

const (
	// LinkBlocks means the first ticket must finish before the second.
	LinkBlocks LinkKind = "blocks"
	// LinkRelates means the tickets are related, with no order between them.
	LinkRelates LinkKind = "related"
)

// Unlinker removes a link Link recorded, then reads the tickets back and
// fails unless it is gone; a link not there is no error. It is apart from
// Tracker because not every tracker can.
type Unlinker interface {
	Unlink(ctx context.Context, from, to string, kind LinkKind) error
}

// Blocked is a ticket waiting on unfinished blockers, listed by key.
type Blocked struct {
	Ticket
	By []string
}

// Held is a ticket a person must fix before it can be built.
type Held struct {
	Ticket
	Reason string
}

// ReadySet is a status's tickets sorted into those ready to build (in the
// tracker's priority order), those waiting on blockers, and those held for a
// person. LeftOut is, for a keyed query only, the picked tickets that are
// not in the ready status or cannot be read, each with why. Linked is each
// listed ticket's blockers by key, finished or not, empty for one with
// none, so a link removed in the tracker shows at the next listing
// ; a ticket missing from it was not read for links.
type ReadySet struct {
	Ready   []Ticket
	Blocked []Blocked
	Held    []Held
	LeftOut []Held
	Linked  map[string][]string
	// Closed is, by ticket, its blockers closed without their work done,
	// which hold it no longer as they will never merge. A ticket
	// with none is missing from it.
	Closed map[string][]string
}

// Candidate is a ticket with the tickets blocking it.
type Candidate struct {
	Ticket
	Blockers []Blocker
}

// Blocker is one ticket blocking a candidate, and whether it is finished:
// done, in the tracker's done category, or closed without its work done, in
// a status the pack names so or the tracker's own canceled category. A
// closed blocker never merges, so it holds nobody.
type Blocker struct {
	Key    string
	Done   bool
	Closed bool
}

// Classify splits candidates, already in the tracker's order, into ready,
// blocked and held, keeping that order in each list. A ticket without
// findable criteria is held, never ready, whatever its blockers say.
func Classify(cs []Candidate) ReadySet {
	var set ReadySet
	for _, c := range cs {
		if set.Linked == nil {
			set.Linked = map[string][]string{}
		}
		set.Linked[c.Key] = blockerKeys(c.Blockers)
		if closed := closedWithoutWork(c.Blockers); len(closed) > 0 {
			if set.Closed == nil {
				set.Closed = map[string][]string{}
			}
			set.Closed[c.Key] = closed
		}
		if !HasCriteria(c.Description) {
			set.Held = append(set.Held, Held{Ticket: c.Ticket, Reason: ReasonNoCriteria})
			continue
		}
		if open := unfinished(c.Blockers); len(open) > 0 {
			set.Blocked = append(set.Blocked, Blocked{Ticket: c.Ticket, By: open})
			continue
		}
		set.Ready = append(set.Ready, c.Ticket)
	}
	return set
}

func blockerKeys(bs []Blocker) []string {
	keys := make([]string, len(bs))
	for i, b := range bs {
		keys[i] = b.Key
	}
	return keys
}

func unfinished(bs []Blocker) []string {
	var open []string
	for _, b := range bs {
		if !b.Done && !b.Closed {
			open = append(open, b.Key)
		}
	}
	return open
}

func closedWithoutWork(bs []Blocker) []string {
	var closed []string
	for _, b := range bs {
		if b.Closed && !b.Done {
			closed = append(closed, b.Key)
		}
	}
	return closed
}
