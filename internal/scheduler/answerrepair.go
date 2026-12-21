package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// noReport is how a hold for a builder turn that ended with no report
// reads, whichever kind of turn it was.
const noReport = "no afm-report block"

// HeldAsks are the records the repair of an earlier hold reads: the
// builder's requests and the ticket's stalls. *store.Store is one.
type HeldAsks interface {
	Asks
	ListSubjectEvents(ctx context.Context, runID int64, subject string, kinds ...string) ([]store.Event, error)
}

// AnsweredSinceHeld are the answers to the requests key's builder had open
// when afm last stalled its ticket in run runID for a turn with no report,
// given since; none when that stall was for anything else. Before afm
// waited on answers, such a ticket was held when it should have gone on
// with the answer, so the server resumes it once.
func AnsweredSinceHeld(ctx context.Context, st HeldAsks, runID int64, key string) ([]Ask, error) {
	evs, err := st.ListSubjectEvents(ctx, runID, key, EventStalled)
	if err != nil {
		return nil, fmt.Errorf("read %s's stalls: %w", key, err)
	}
	if len(evs) == 0 {
		return nil, nil
	}
	last := evs[len(evs)-1]
	if !forNoReport(last) {
		return nil, nil
	}
	asks, err := TicketAsks(ctx, st, runID, key)
	if err != nil {
		return nil, err
	}
	var out []Ask
	for _, a := range asks {
		if !a.Open && !a.Asked.After(last.CreatedAt) && a.Answered.After(last.CreatedAt) {
			out = append(out, a)
		}
	}
	return out, nil
}

// forNoReport reports whether the stall was for a turn with no report; one
// whose body cannot be read was not.
func forNoReport(e store.Event) bool {
	var b stallBody
	if err := json.Unmarshal([]byte(e.Body), &b); err != nil {
		return false
	}
	return strings.Contains(b.Reason, noReport)
}

// AnswersNote is the answers as a note for the builder resumed with them.
func AnswersNote(answers []Ask) string {
	lines := make([]string, len(answers))
	for i, a := range answers {
		lines[i] = a.Answer
	}
	return "Your turn ended while you waited on an answer, and afm held the ticket before it came. It came: " +
		strings.Join(lines, " ")
}
