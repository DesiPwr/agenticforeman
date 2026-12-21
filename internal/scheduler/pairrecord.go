package scheduler

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// After each run, afm records for every pair of its tickets whether their
// changes overlapped and, for pairs built together, whether they
// conflicted and how it was resolved. These events keep what
// that record is made from: the files each pull request changed, and the
// files a base update left in conflict. Base merges (EventBaseMerged)
// keep the conflicts builders resolved.

// EventPRFiles is written each time afm reads the files a ticket's pull
// request changes. The body is a PRFilesBody.
const EventPRFiles = "pr_files"

// EventConflictsLeft is written when a ticket's builder could not resolve
// a base update's conflicts, so the ticket is held for the operator. The
// body is a ConflictsLeft.
const EventConflictsLeft = "conflicts_left"

// PRFilesBody is the files a pull request changed at Head.
type PRFilesBody struct {
	Head  string   `json:"head,omitempty"`
	Files []string `json:"files"`
}

// ConflictsLeft is the files a base update left in conflict.
type ConflictsLeft struct {
	Files []string `json:"files"`
}

func (s *Scheduler) recordEvent(ctx context.Context, key, kind string, body any) {
	b, err := json.Marshal(body)
	if err == nil {
		_, err = s.d.Store.AppendEvent(context.WithoutCancel(ctx), store.Event{RunID: s.cfg.RunID, Kind: kind, Subject: key, Body: string(b)})
	}
	if err != nil {
		s.log.Warn("record for the run's pair record", "ticket", key, "kind", kind, "err", err)
	}
}

// TicketChanges reads each ticket's changes from a run's events: the files
// its pull request changed when last read, every file its base updates
// conflicted in, and those left in conflict. A body that does not read is
// skipped.
func TicketChanges(evs []store.Event) map[string]plan.TicketChanges {
	out := map[string]plan.TicketChanges{}
	for _, e := range evs {
		if c, ok := withChange(out[e.Subject], e); ok {
			out[e.Subject] = c
		}
	}
	return out
}

// withChange is c with what event e says its ticket changed, and whether
// e said anything that reads.
func withChange(c plan.TicketChanges, e store.Event) (plan.TicketChanges, bool) {
	switch e.Kind {
	case EventPRFiles:
		var b PRFilesBody
		if json.Unmarshal([]byte(e.Body), &b) != nil {
			return c, false
		}
		c.Files = slices.Clone(b.Files)
	case EventBaseMerged:
		var m BaseMerge
		if json.Unmarshal([]byte(e.Body), &m) != nil {
			return c, false
		}
		c.Conflicts = addNew(c.Conflicts, m.Conflicts)
	case EventConflictsLeft:
		var l ConflictsLeft
		if json.Unmarshal([]byte(e.Body), &l) != nil {
			return c, false
		}
		c.Unresolved = addNew(c.Unresolved, l.Files)
	default:
		return c, false
	}
	return c, true
}

// addNew is list with each of files not in it yet added.
func addNew(list, files []string) []string {
	for _, f := range files {
		if !slices.Contains(list, f) {
			list = append(list, f)
		}
	}
	return list
}

// RecordEventKinds are the event kinds a run's pair record is read from.
var RecordEventKinds = []string{EventPRFiles, EventBaseMerged, EventConflictsLeft}
