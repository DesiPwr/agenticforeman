package decision

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// MaxFilingAttempts is how many failed tries to file a decision's question
// afm makes before leaving it in the inbox with the error.
const MaxFilingAttempts = 3

// filingBackoff is how long after its nth failed try a decision's question
// waits before the next: one minute, then four.
func filingBackoff(n int) time.Duration { return time.Minute << (2 * (n - 1)) }

// Marker is what a decision's question carries so afm finds it again in
// the tracker, as Question.Marker writes it.
func Marker(id int64) string { return fmt.Sprintf("afm-decision-%d", id) }

// Filing says how FileQuestions files. The zero value files every decision
// that is due, now.
type Filing struct {
	// Now is the time tries are judged by; zero means time.Now.
	Now time.Time
	// Force tries a decision whose tries are spent or not yet due, as when
	// a person asks for it.
	Force bool
	// Allow is asked before each new ticket; false leaves the decision
	// for a later call. Nil allows every one.
	Allow func() bool
	// Because is why the decisions are filed, kept with each ticket, such
	// as BecauseAsked.
	Because string
}

// Filed is what FileQuestions did: the tickets it made, and whether Allow
// held one back. Tickets is, by decision id, the question ticket filed or
// found for it, as the tracker returned it.
type Filed struct {
	Keys    []string
	Capped  bool
	Tickets map[int64]tracker.Ticket
}

// FileInTracker files each due open decision's question, as FileQuestions
// does with a Filing that only says why, because.
func FileInTracker(ctx context.Context, st TrackerStore, tr Filer, q tracker.Query, open []store.PersonDecision, because string) error {
	_, err := FileQuestions(ctx, st, tr, q, open, Filing{Because: because})
	return err
}

// FileQuestions files a question ticket for each open decision that has
// none yet, in q's team and project, blocking the first held ticket (else
// the first affected one), blocking the other held ones and related to the
// rest. A ticket request's question is related to all of them. Each is filed
// under the parent questionParent finds.
//
// A decision is never asked twice (an early version filed about 360 duplicates). An
// open question already carrying its marker is linked rather than a new
// one filed, when the tracker can look. Once the tracker returns a key, it
// is kept, even when the ticket reads back otherwise: that is noted on the
// decision and returned as an error, never filed again. A try that gets no
// key is counted and tried again after a backoff, up to MaxFilingAttempts,
// then left in the inbox with its error. A decision with no one-line
// question is not filed, with an error wrapping store.ErrNoTitle, and not
// counted as a try: its question is never cut short to make a title.
// Failures are returned after trying the rest.
func FileQuestions(ctx context.Context, st TrackerStore, tr Filer, q tracker.Query, open []store.PersonDecision, f Filing) (Filed, error) {
	if f.Now.IsZero() {
		f.Now = time.Now()
	}
	var res Filed
	var errs []error
	for _, d := range open {
		if d.TrackerKey != "" || !f.due(d) {
			continue
		}
		key, filed, err := fileOne(ctx, st, tr, q, d, f, &res)
		if filed {
			res.Keys = append(res.Keys, key)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("decision %d: %w", d.ID, err))
		}
	}
	return res, errors.Join(errs...)
}

// due reports whether d may be tried now.
func (f Filing) due(d store.PersonDecision) bool {
	if f.Force || d.TrackerAttempts == 0 {
		return true
	}
	return d.TrackerAttempts < MaxFilingAttempts && !f.Now.Before(d.TrackerRetryAt)
}

// fileOne links d's existing question or files a new one, reporting the
// key of a ticket it made.
func fileOne(ctx context.Context, st TrackerStore, tr Filer, q tracker.Query, d store.PersonDecision, f Filing, res *Filed) (string, bool, error) {
	title, err := d.OneLine()
	if err != nil {
		return "", false, err //nolint:wrapcheck // the store's error says what is missing
	}
	blocks := d.Tickets[0]
	if len(d.Hold) > 0 {
		blocks = d.Hold[0]
	}
	qn := question(d, q, blocks, title)
	// A ticket request never holds up a ticket in the tracker: afm holds
	// one whose criterion it moves itself, and a follow-up waits for no
	// one (a ticket once waited for good on its requests' questions).
	request := d.Asker == AskerTicketRequest
	if request {
		qn.Link = tracker.LinkRelates
	}
	found, err := findQuestion(ctx, tr, q, d)
	if err != nil {
		return "", false, failed(ctx, st, d, f, err)
	}
	if found.Key != "" {
		if err := st.SetPersonDecisionTicket(ctx, d.ID, found.Key, found.URL, f.Because); err != nil {
			return "", false, err //nolint:wrapcheck // store errors say what failed
		}
		res.keep(d.ID, found)
		// Linked as filing it would have; a link already there is kept.
		return "", false, errors.Join(tr.Link(ctx, found.Key, blocks, cmp.Or(qn.Link, tracker.LinkBlocks)),
			linkOthers(ctx, tr, found.Key, qn, d))
	}
	if f.Allow != nil && !f.Allow() {
		res.Capped = true
		return "", false, nil
	}
	var parentErr error
	qn.Parent, parentErr = questionParent(ctx, tr, d, blocks)
	t, fileErr := tr.FileQuestion(ctx, qn)
	if t.Key == "" {
		return "", false, failed(ctx, st, d, f, errors.Join(parentErr, fileErr))
	}
	res.keep(d.ID, t)
	fileErr = errors.Join(parentErr, fileErr)
	// Kept before linking, so a failed link never files the question twice.
	if err := st.SetPersonDecisionTicket(ctx, d.ID, t.Key, t.URL, f.Because); err != nil {
		return t.Key, true, errors.Join(fileErr, err)
	}
	var errs []error
	if fileErr != nil {
		errs = append(errs, fileErr, st.NotePersonDecisionTracker(ctx, d.ID, fileErr.Error()))
	}
	return t.Key, true, errors.Join(append(errs, linkOthers(ctx, tr, t.Key, qn, d))...)
}

// keep records decision id's question ticket.
func (r *Filed) keep(id int64, t tracker.Ticket) {
	if r.Tickets == nil {
		r.Tickets = map[int64]tracker.Ticket{}
	}
	r.Tickets[id] = t
}

// questionParent is the ticket d's question is filed under, so its owner
// can be told: the epic for an intake's question, which blocks the epic
// itself, else the parent of the ticket it blocks or relates to, "" when
// that has none. An error says why no parent was found, and never stops the
// question being filed: an unowned question beats one nobody can see.
func questionParent(ctx context.Context, tr Filer, d store.PersonDecision, blocks string) (string, error) {
	intake := d.IntakeID != 0
	g, ok := tr.(ticketGetter)
	if !ok {
		if intake {
			return blocks, nil
		}
		return "", nil
	}
	t, err := g.Get(ctx, blocks)
	switch {
	case intake && !errors.Is(err, tracker.ErrNotFound):
		return blocks, nil
	case err != nil:
		return "", fmt.Errorf("filed with no parent: read %s: %w", blocks, err)
	}
	return t.Parent, nil
}

// findQuestion is d's open question already in the tracker, if the
// tracker can look and has one; none found is no error.
func findQuestion(ctx context.Context, tr Filer, q tracker.Query, d store.PersonDecision) (tracker.Ticket, error) {
	finder, ok := tr.(tracker.QuestionFinder)
	if !ok {
		return tracker.Ticket{}, nil
	}
	t, err := finder.FindQuestion(ctx, q, Marker(d.ID))
	if errors.Is(err, tracker.ErrNotFound) || errors.Is(err, tracker.ErrUnsupported) {
		return tracker.Ticket{}, nil
	}
	return t, err //nolint:wrapcheck // tracker errors say what failed
}

// failed counts a try that got no ticket, so the next waits its backoff.
func failed(ctx context.Context, st TrackerStore, d store.PersonDecision, f Filing, err error) error {
	if err == nil {
		err = errors.New("the tracker returned no key")
	}
	retry := f.Now.Add(filingBackoff(d.TrackerAttempts + 1))
	return errors.Join(err, st.FailPersonDecisionFiling(ctx, d.ID, err.Error(), retry))
}

// linkOthers links question key to each ticket d affects but qn.Blocks,
// which FileQuestion linked: blocking a held one unless qn only relates.
func linkOthers(ctx context.Context, tr Filer, key string, qn tracker.Question, d store.PersonDecision) error {
	var errs []error
	for _, k := range d.Tickets {
		if k == qn.Blocks {
			continue
		}
		kind := tracker.LinkRelates
		if slices.Contains(d.Hold, k) && qn.Link != tracker.LinkRelates {
			kind = tracker.LinkBlocks
		}
		errs = append(errs, tr.Link(ctx, key, k, kind))
	}
	return errors.Join(errs...)
}
