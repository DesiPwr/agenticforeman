package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

// waitClock is a store's clock a test moves on by hand.
type waitClock struct{ now time.Time }

func (c *waitClock) add(d time.Duration) { c.now = c.now.Add(d) }

// openClocked opens a store whose clock only moves when the test moves it,
// with a run to note waits in.
func openClocked(t *testing.T) (*Store, *waitClock) {
	t.Helper()
	s, _ := openTest(t)
	c := &waitClock{now: time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)}
	s.now = func() time.Time { return c.now }
	return s, c
}

func createRun(t *testing.T, s *Store) Run { t.Helper(); return createRunIn(t, s, "o/r") }

func TestNotePRWaitKeepsSinceWhileTheWaitStaysTheSame(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, clock := openClocked(t)
	r := createRun(t, st)
	w, err := st.NotePRWait(ctx, r.ID, "DEV-1", 8, PRWaitReview, "approval on GitHub")
	if err != nil {
		t.Fatal(err)
	}
	first := w.Since
	if w.Kind != PRWaitReview || first.IsZero() || w.Notified {
		t.Fatalf("first note = %+v", w)
	}
	clock.add(time.Hour)
	if w, err = st.NotePRWait(ctx, r.ID, "DEV-1", 8, PRWaitReview, "approval on GitHub; CI failed: test"); err != nil {
		t.Fatal(err)
	}
	if !w.Since.Equal(first) || w.Waits != "approval on GitHub; CI failed: test" {
		t.Errorf("same wait again = %+v, want since %v kept and the new waits", w, first)
	}
	if err := st.MarkPRWaitNotified(ctx, r.ID, "DEV-1", 8, PRWaitReview); err != nil {
		t.Fatal(err)
	}
	clock.add(time.Hour)
	if w, err = st.NotePRWait(ctx, r.ID, "DEV-1", 8, PRWaitReady, "ready to merge"); err != nil {
		t.Fatal(err)
	}
	if w.Kind != PRWaitReady || !w.Since.After(first) || w.Notified {
		t.Errorf("a new kind of wait = %+v, want a new since and not notified", w)
	}
	waits, err := st.PRWaits(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := waits["DEV-1"]; got.Kind != PRWaitReady || got.PR != 8 {
		t.Errorf("PRWaits = %+v", waits)
	}
}

func TestNotePRWaitWithNoKindClearsItAndAskingHappensOncePerPR(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openClocked(t)
	r := createRun(t, st)
	if w, err := st.NotePRWait(ctx, r.ID, "DEV-1", 8, "", ""); err != nil || w.Kind != "" {
		t.Fatalf("clearing what never waited = %+v, %v", w, err)
	}
	if _, err := st.NotePRWait(ctx, r.ID, "DEV-1", 8, PRWaitReview, "approval on GitHub"); err != nil {
		t.Fatal(err)
	}
	asked, err := st.MarkPRWaitAsked(ctx, r.ID, "DEV-1", 8, []string{"ann", "org/backend"})
	if err != nil || !asked {
		t.Fatalf("first ask = %v, %v", asked, err)
	}
	if asked, err = st.MarkPRWaitAsked(ctx, r.ID, "DEV-1", 8, []string{"bob"}); err != nil || asked {
		t.Errorf("second ask = %v, %v; want refused", asked, err)
	}
	w, err := st.NotePRWait(ctx, r.ID, "DEV-1", 8, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if w.Kind != "" || !slices.Equal(w.Asked, []string{"ann", "org/backend"}) || w.AskedAt.IsZero() {
		t.Errorf("cleared = %+v, want no kind but whom it asked kept", w)
	}
	// A new pull request for the ticket may be asked about again.
	if _, err := st.NotePRWait(ctx, r.ID, "DEV-1", 9, PRWaitReview, "approval on GitHub"); err != nil {
		t.Fatal(err)
	}
	if asked, err = st.MarkPRWaitAsked(ctx, r.ID, "DEV-1", 9, []string{"bob"}); err != nil || !asked {
		t.Errorf("ask on a new pull request = %v, %v", asked, err)
	}
}

// Asking again replaces the ask it follows, once: a second ask made from
// the same earlier one is refused, so two sweeps at once ask once.
func TestAskingAgainReplacesTheEarlierAskOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openClocked(t)
	r := createRun(t, st)
	if _, err := st.NotePRWait(ctx, r.ID, "DEV-1", 8, PRWaitReview, "approval on GitHub"); err != nil {
		t.Fatal(err)
	}
	first := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	if ok, err := st.MarkPRWaitAskedAt(ctx, r.ID, "DEV-1", 8, []string{"ann"}, time.Time{}, first); err != nil || !ok {
		t.Fatalf("first ask = %v, %v", ok, err)
	}
	again := first.Add(2 * time.Hour)
	if ok, err := st.MarkPRWaitAskedAt(ctx, r.ID, "DEV-1", 8, []string{"ann", "bob"}, first, again); err != nil || !ok {
		t.Fatalf("asking again = %v, %v", ok, err)
	}
	if ok, err := st.MarkPRWaitAskedAt(ctx, r.ID, "DEV-1", 8, []string{"carol"}, first, again); err != nil || ok {
		t.Errorf("asking again from the replaced ask = %v, %v; want refused", ok, err)
	}
	w, err := st.NotePRWait(ctx, r.ID, "DEV-1", 8, PRWaitReview, "approval on GitHub")
	if err != nil || !w.AskedAt.Equal(again) || !slices.Equal(w.Asked, []string{"ann", "bob"}) {
		t.Errorf("wait = %+v, %v; want ann and bob asked at the second ask", w, err)
	}
}

// A push gives a pull request a new head: the wait on it starts anew, so
// the webhook is told again, but whom afm asked stays, as it asks once.
func TestNotePRWaitOnANewHeadStartsTheWaitAnew(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, clock := openClocked(t)
	r := createRun(t, st)
	w, err := st.NotePRWaitAt(ctx, r.ID, "DEV-1", 8, "sha1", PRWaitReview, "approval on GitHub")
	if err != nil {
		t.Fatal(err)
	}
	first := w.Since
	if err := st.MarkPRWaitNotified(ctx, r.ID, "DEV-1", 8, PRWaitReview); err != nil {
		t.Fatal(err)
	}
	if _, err := st.MarkPRWaitAsked(ctx, r.ID, "DEV-1", 8, []string{"ann"}); err != nil {
		t.Fatal(err)
	}
	clock.add(time.Minute)
	if w, err = st.NotePRWaitAt(ctx, r.ID, "DEV-1", 8, "sha1", PRWaitReview, "approval on GitHub"); err != nil {
		t.Fatal(err)
	}
	if !w.Since.Equal(first) || !w.Notified || w.Head != "sha1" {
		t.Fatalf("same head = %+v, want the same wait", w)
	}
	// A held ticket's wait does not know the head: it keeps the wait.
	if w, err = st.NotePRWaitAt(ctx, r.ID, "DEV-1", 8, "", PRWaitReview, "approval on GitHub"); err != nil {
		t.Fatal(err)
	}
	if !w.Since.Equal(first) || !w.Notified || w.Head != "sha1" {
		t.Fatalf("unknown head = %+v, want the same wait and head", w)
	}
	clock.add(time.Minute)
	if w, err = st.NotePRWaitAt(ctx, r.ID, "DEV-1", 8, "sha2", PRWaitReview, "approval on GitHub"); err != nil {
		t.Fatal(err)
	}
	if !w.Since.After(first) || w.Notified || w.Head != "sha2" || !slices.Equal(w.Asked, []string{"ann"}) {
		t.Fatalf("new head = %+v, want a new wait, not notified, whom afm asked kept", w)
	}
	waits, err := st.PRWaits(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := waits["DEV-1"]; got.Head != "sha2" || got.Notified {
		t.Errorf("PRWaits = %+v", got)
	}
}

// What GitHub said of the pull request is kept with its wait, so the inbox
// and the epic page answer from the store without asking GitHub.
func TestNotePRWaitReadKeepsWhatGitHubSaid(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openClocked(t)
	r := createRun(t, st)
	read := PRRead{Review: "REVIEW_REQUIRED", Dismissed: []string{"ann", "bob"}, Title: "feat: merges (DEV-1)", URL: "https://github.com/o/r/pull/8"}
	if _, err := st.NotePRWaitRead(ctx, r.ID, "DEV-1", 8, "sha1", PRWaitReview, "approval on GitHub", read); err != nil {
		t.Fatal(err)
	}
	waits, err := st.PRWaits(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := waits["DEV-1"]
	if got.Read.Review != read.Review || !slices.Equal(got.Read.Dismissed, read.Dismissed) || got.Read.Title != read.Title || got.Read.URL != read.URL {
		t.Fatalf("recorded = %+v, want the read %+v kept", got, read)
	}
	// A note with nothing read, as for a held ticket, forgets the old read.
	if _, err := st.NotePRWait(ctx, r.ID, "DEV-1", 8, PRWaitHeld, "held"); err != nil {
		t.Fatal(err)
	}
	if waits, err = st.PRWaits(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	if got := waits["DEV-1"]; got.Read.Review != "" || got.Read.Dismissed != nil || got.Read.Title != "" || got.Read.URL != "" {
		t.Fatalf("after a held note = %+v, want no read kept", got)
	}
}

// A ticket's wait can be set alone, leaving its state and pull request.
func TestSetTicketWaitsLeavesTheRestOfTheTicket(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openClocked(t)
	r := createRun(t, st)
	if err := st.SaveTicket(ctx, Ticket{RunID: r.ID, Key: "DEV-1", State: "review", Branch: "afm/dev-1", PR: 8}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetTicketWaits(ctx, r.ID, "DEV-1", "CI fix waits: DEV-2 holds o/r:api"); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetTicket(ctx, r.ID, "DEV-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Waits != "CI fix waits: DEV-2 holds o/r:api" || got.State != "review" || got.PR != 8 || got.Branch != "afm/dev-1" {
		t.Fatalf("ticket = %+v", got)
	}
	if err := st.SetTicketWaits(ctx, r.ID, "DEV-9", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown ticket: err = %v, want ErrNotFound", err)
	}
}
