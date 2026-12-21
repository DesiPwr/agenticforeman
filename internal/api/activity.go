package api

import (
	"context"
	"fmt"
	"net/http"
	"time"
)

// Who acts on an epic now, or next.
const (
	WhoAFM = "afm" // afm itself, or one of its agents as Agent says
	WhoYou = "you" // the person reading the page
)

// LinkEpic is a link to the epic's own page, for a turn of the person's
// that no needs-me item stands for, such as starting the build.
const LinkEpic = "epic"

// Activity is what afm is doing on an epic now and what comes next, so a
// person can tell "nothing needs you" from "stuck". Feed is the latest
// steps across the tickets of its run building now, newest first; empty
// while none builds. Problem is an error afm hit for the epic, nil while
// there is none.
type Activity struct {
	Now     ActivityLine     `json:"now"`
	Next    ActivityLine     `json:"next"`
	Feed    []FeedStep       `json:"feed"`
	Problem *ActivityProblem `json:"problem,omitempty"`
}

// ActivityLine is one line of an epic's activity: who acts (WhoAFM or
// WhoYou), the agent or step when afm does, what in plain words, and since
// when, nil when not known or not begun. Link, on the person's turn, is
// where they act: a needs-me item, or one of Kind LinkEpic for the epic's
// page.
type ActivityLine struct {
	Who   string     `json:"who"`
	Agent string     `json:"agent,omitempty"`
	Text  string     `json:"text"`
	Since *time.Time `json:"since,omitempty"`
	Link  *NeedItem  `json:"link,omitempty"`
}

// FeedStep is one step a run took on a ticket: which, who (an agent's role,
// "afm" or a person), what it did, and when.
type FeedStep struct {
	Run    int64     `json:"run"`
	Ticket string    `json:"ticket"`
	Agent  string    `json:"agent"`
	Text   string    `json:"text"`
	At     time.Time `json:"at"`
}

// ActivityProblem is an error afm hit for an epic, in plain words, when it
// happened, and what afm does next: Then says it, and RetryAt is when afm
// tries again on its own, nil when it waits for a person.
type ActivityProblem struct {
	Text    string     `json:"text"`
	At      *time.Time `json:"at,omitempty"`
	Then    string     `json:"then"`
	RetryAt *time.Time `json:"retry_at,omitempty"`
}

// withLists is a with every list [] rather than nil.
func (a Activity) withLists() Activity {
	a.Feed = orEmpty(a.Feed)
	return a
}

// EventHomeChanged is the one event of GET /home/events: what Home and the
// epics' pages show may have changed, so read them again.
const EventHomeChanged = "home_changed"

// homeEvents streams EventHomeChanged each time Home's pulse moves, until
// the caller hangs up, so a page shows afm's progress without a reload.
func (s *Server) homeEvents(w http.ResponseWriter, r *http.Request) {
	hb, ok := s.b.(HomeBackend)
	if !ok {
		s.answer(w, nil, fmt.Errorf("this server has no home page: %w", ErrNotFound))
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, errorResponse{Error: "streaming is not supported"})
		return
	}
	p := pulseWatch{hb: hb}
	s.follow(w, r, flusher, 0, p.changes)
}

// pulseWatch turns Home's pulse into events: none at the first look, which
// is the baseline, then one each time the pulse moves. The stream's IDs
// count the changes it saw; a reconnect starts a new count, and the page
// reads Home afresh on reconnecting anyway.
type pulseWatch struct {
	hb    HomeBackend
	last  string
	seen  bool
	count int64
}

func (p *pulseWatch) changes(ctx context.Context, _ int64) ([]Event, error) {
	pulse, err := p.hb.HomePulse(ctx)
	if err != nil {
		return nil, fmt.Errorf("read what home shows: %w", err)
	}
	if !p.seen || pulse == p.last {
		p.seen, p.last = true, pulse
		return nil, nil
	}
	p.last = pulse
	p.count++
	return []Event{{ID: p.count, Kind: EventHomeChanged, At: time.Now()}}, nil
}
