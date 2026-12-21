package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// A ticket's title and criteria as afm read them from the tracker. The
// first read of a ticket in a run is recorded as read, and any later read
// that differs from the last one recorded as changed, so a ticket resumed,
// retried or sent round again is judged by its criteria as they are now,
// never as planning read them.
const (
	EventCriteriaRead    = "criteria_read"
	EventCriteriaChanged = "criteria_changed"
)

const criteriaChangedMessage = "criteria changed in the tracker"

type criteriaBody struct {
	Title    string `json:"title"`
	Criteria string `json:"criteria"`
	Message  string `json:"message,omitempty"`
	Diff     string `json:"diff,omitempty"`
	// Untold is a change the builder has not been told of yet, such as one
	// the push read: the next job to prompt the builder tells it.
	Untold string `json:"untold,omitempty"`
}

// readTicket reads the ticket's title and criteria from the tracker again
// and builds, reviews and ships from them. A change since the last read is
// recorded with a short diff and kept as a note for the builder. A ticket
// that cannot be read, or whose criteria can no longer be found, keeps the
// text last read: a build mid-way is not the place to hold it.
func (j *job) readTicket(ctx context.Context) {
	j.read = true
	t, err := j.s.d.Tracker.Get(ctx, j.t.Key)
	if err != nil {
		j.s.log.Warn("read the ticket's criteria again; keeps those read last", "ticket", j.t.Key, "err", err)
		return
	}
	if !tracker.HasCriteria(t.Description) {
		j.s.log.Warn("the ticket's criteria cannot be found in the tracker; keeps those read last", "ticket", j.t.Key)
		return
	}
	was, recorded := j.lastRead(ctx)
	now := criteriaBody{Title: t.Title, Criteria: tracker.Criteria(t.Description)}
	j.t.Title, j.t.Description = t.Title, t.Description
	if t.URL != "" {
		j.t.URL = t.URL
	}
	diff := criteriaDiff(was, now)
	switch {
	case diff != "":
		now.Message, now.Diff = criteriaChangedMessage, diff
		j.criteriaEvent(ctx, EventCriteriaChanged, now)
		j.criteriaNote, j.untold = changedNote(now), diff
		j.s.log.Info(criteriaChangedMessage, "ticket", j.t.Key, "diff", diff)
		// An open pull request carries them at once, not at the next push.
		j.s.describe(ctx, j.t, j.pr, whyCriteriaChanged)
	case was.Untold != "":
		// An earlier job saw the change but never told the builder; this
		// read takes the telling over, and records that it has.
		j.criteriaNote, j.untold = changedNote(criteriaBody{Diff: was.Untold, Criteria: now.Criteria}), was.Untold
		j.criteriaEvent(ctx, EventCriteriaRead, now)
	case !recorded:
		j.criteriaEvent(ctx, EventCriteriaRead, now)
	}
}

// keepUntold records a change this job read but never told the builder of,
// so the next job to prompt it does.
func (j *job) keepUntold(ctx context.Context) {
	if j.untold == "" {
		return
	}
	j.criteriaEvent(ctx, EventCriteriaRead, criteriaBody{Title: j.t.Title, Criteria: tracker.Criteria(j.t.Description), Untold: j.untold})
	j.untold = ""
}

// rereadCriteria is the review gate's read of the ticket before each QA
// and review: the criteria as they are now, or as last read when
// the tracker cannot say, and the note for the builder's next fix prompt
// when this read saw them change.
func (j *job) rereadCriteria(ctx context.Context) (criteria, note string) {
	before := j.criteriaNote
	j.criteriaNote = ""
	j.readTicket(ctx)
	note = strings.TrimPrefix(j.criteriaNote, "\n")
	if note == "" {
		j.criteriaNote = before
	}
	return tracker.Criteria(j.t.Description), note
}

// notes are what changed since the builder's last turn that its first
// prompt or brief must say: the pull request's branch and the base merged
// in and the criteria reworded. The prompt they go in tells the builder of
// the change.
func (j *job) notes() string {
	j.untold = ""
	return j.pullNote() + j.catchUpNote() + j.criteriaNote
}

// lastRead is the ticket's title and criteria as last recorded: in this
// run, else in the run the ticket was resumed or carried from, else as the
// job was given them. recorded says whether this run has a record.
func (j *job) lastRead(ctx context.Context) (criteriaBody, bool) {
	runs := []int64{j.s.cfg.RunID}
	if j.resumed != nil {
		runs = append(runs, j.resumed.RunID)
	}
	if j.carried != nil {
		runs = append(runs, j.carried.run)
	}
	for i, run := range runs {
		if run == 0 || (i > 0 && run == j.s.cfg.RunID) {
			continue
		}
		evs, err := j.s.d.Store.ListSubjectEvents(ctx, run, j.t.Key, EventCriteriaRead, EventCriteriaChanged)
		if err != nil {
			j.s.log.Warn("read the ticket's last criteria", "ticket", j.t.Key, "run", run, "err", err)
			continue
		}
		if len(evs) == 0 {
			continue
		}
		var b criteriaBody
		if err := json.Unmarshal([]byte(evs[len(evs)-1].Body), &b); err != nil {
			j.s.log.Warn("decode the ticket's last criteria", "ticket", j.t.Key, "err", err)
			continue
		}
		return b, i == 0
	}
	return criteriaBody{Title: j.t.Title, Criteria: tracker.Criteria(j.t.Description)}, false
}

func (j *job) criteriaEvent(ctx context.Context, kind string, b criteriaBody) {
	body, err := json.Marshal(b)
	if err != nil {
		j.s.log.Warn("encode the ticket's criteria", "ticket", j.t.Key, "err", err)
		return
	}
	j.s.appendEvent(ctx, store.Event{Kind: kind, Subject: j.t.Key, Body: string(body)})
}

// criteriaDiff is what changed from was to now: the title, then each
// criterion gone and each one new. Empty when nothing did.
func criteriaDiff(was, now criteriaBody) string {
	var lines []string
	if was.Title != now.Title {
		lines = append(lines, fmt.Sprintf("title: %s -> %s", was.Title, now.Title))
	}
	before, after := tracker.SectionItems(was.Criteria), tracker.SectionItems(now.Criteria)
	for _, item := range before {
		if !slices.Contains(after, item) {
			lines = append(lines, "- "+item)
		}
	}
	for _, item := range after {
		if !slices.Contains(before, item) {
			lines = append(lines, "+ "+item)
		}
	}
	return strings.Join(lines, "\n")
}

// changedNote tells the builder the criteria it may have read are not the
// ticket's any more, and gives the current ones.
func changedNote(b criteriaBody) string {
	return fmt.Sprintf(`
The ticket's %s since afm last read them. What changed:
%s
Build to the current criteria, and drop any work for a criterion that is gone:
%s
`, criteriaChangedMessage, b.Diff, b.Criteria)
}
