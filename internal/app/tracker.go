package app

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// trackerWait is the longest the ticket page waits for the tracker, so a
// slow tracker leaves the rest of the page loaded.
const trackerWait = 10 * time.Second

// TicketTracker reads a run's ticket from the tracker. A tracker that
// cannot be opened or read is the answer's Reason, with the plan's title,
// since the page around it still has afm's own record to show.
func (b *backend) TicketTracker(ctx context.Context, ref api.RunRef, key string) (api.TrackerTicket, error) {
	r, _, err := b.ticketOrPlanned(ctx, ref, key)
	if err != nil {
		return api.TrackerTicket{}, err
	}
	out := api.TrackerTicket{Key: key}
	ctx, cancel := context.WithTimeout(ctx, trackerWait)
	defer cancel()
	tr, err := b.cfg.Tracker()
	if err == nil {
		t, getErr := tr.Get(ctx, key)
		if getErr == nil {
			out.Title, out.URL, out.Status, out.AfterMerge = t.Title, t.URL, t.Status, afterMergeSteps(t.Description)
			return out, nil
		}
		err = getErr
	}
	out.Reason = "the tracker could not be read: " + err.Error()
	out.Title = b.plannedTitle(ctx, r.ID, key)
	return out, nil
}

// plannedTitle is the ticket's title in the run's plan, approved or not,
// or "" when there is none to read.
func (b *backend) plannedTitle(ctx context.Context, runID int64, key string) string {
	saved, err := b.st.GetPlan(ctx, runID)
	if err != nil {
		return ""
	}
	p, err := plan.Load(saved.Body)
	if err != nil {
		return ""
	}
	e, _ := p.Ticket(key)
	return e.Title
}

var (
	// afterMergeHeading is a line naming the after-merge steps: a Markdown
	// or bold heading starting "After merge", such as "## After merge, by a
	// person".
	afterMergeHeading = regexp.MustCompile(`(?i)^(#{1,6}\s*|\*\*)after[ -]merge\b`)
	anyHeading        = regexp.MustCompile(`^(#{1,6}\s|\*\*[^*]+\*\*\s*$)`)
	stepMark          = regexp.MustCompile(`^([-*+]|\d+[.)])\s+`)
)

// afterMergeSteps are the lines under a ticket description's after-merge
// heading, up to the next heading, without their bullets or numbers.
func afterMergeSteps(desc string) []string {
	var steps []string
	in := false
	for _, line := range strings.Split(desc, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case afterMergeHeading.MatchString(line):
			in = true
		case !in || line == "":
		case anyHeading.MatchString(line):
			return steps
		default:
			steps = append(steps, stepMark.ReplaceAllString(line, ""))
		}
	}
	return steps
}

// mergedAs is a merged pull request's commit: the last word of the merge
// event afm recorded when a person merged in afm, or GitHub's when it was
// merged there, or the commit the sweep noticed for a held ticket merged
// outside afm. "" until it is merged.
func mergedAs(evs []store.Event) string {
	commit := ""
	for _, e := range evs {
		if e.Kind == EventMergeNoticed {
			var m mergeNoticed
			if json.Unmarshal([]byte(e.Body), &m) == nil && m.Commit != "" {
				commit = m.Commit
			}
			continue
		}
		if e.Kind != EventOperatorMerged && e.Kind != github.EventMerged {
			continue
		}
		if _, after, ok := strings.Cut(e.Body, " as "); ok && after != "" {
			commit = strings.TrimSpace(after)
		}
	}
	return commit
}
