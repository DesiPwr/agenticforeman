package app

import (
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

var (
	t1317 = time.Date(2026, 12, 10, 13, 17, 0, 0, time.UTC)
	t1400 = time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)
)

func needs(items ...api.NeedItem) api.NeedsMe {
	n := api.NeedsMe{Items: items}
	for _, it := range items {
		n.Count += it.Count
	}
	return n
}

// Each stage says who acts now, on what, since when, and what comes next,
// with a link on the person's turn.
func TestNowNextForEachStage(t *testing.T) {
	t.Parallel()
	question := api.NeedItem{Kind: api.NeedQuestion, Count: 1, Decision: 3, Text: "REST or gRPC?"}
	approve := api.NeedItem{Kind: api.NeedApprove, Count: 4, Text: "4 drafts and changes wait for approval"}
	plan := api.NeedItem{Kind: api.NeedPlan, Count: 1, Run: 7, Text: "run 7's plan waits for approval"}
	merge := api.NeedItem{Kind: api.NeedMerge, Count: 1, Run: 7, Ticket: "T-1", PR: 8, Text: "ready"}
	building := &buildNow{run: store.Run{ID: 7, StartedAt: t1317}, tickets: []store.Ticket{
		{Key: "T-1", State: scheduler.StateBuilding},
		{Key: "T-2", State: scheduler.StateBuilding},
		{Key: "T-3", State: scheduler.StateQueued, Waits: "waits for T-1"},
		{Key: "T-4", State: scheduler.StateDone},
	}}
	cases := []struct {
		name      string
		in        activityIn
		now, next string
		who       string
		nextWho   string
		since     *time.Time
		link      string // the kind the person's link goes to; "" for none
	}{
		{name: "reading", in: activityIn{stage: api.EpicReading, since: t1317},
			who: api.WhoAFM, now: "afm is reading the PRD", next: "afm's reviewer reviews it", nextWho: api.WhoAFM, since: &t1317},
		{name: "reviewing", in: activityIn{stage: api.EpicReviewing, epic: api.Epic{EpicRow: api.EpicRow{Latest: "1.2", StartedAt: &t1317}}},
			who: api.WhoAFM, now: "afm's reviewer is reviewing the PRD v1.2", next: "afm's drafter drafts the tickets, or asks you first",
			nextWho: api.WhoAFM, since: &t1317},
		{name: "waiting on questions", in: activityIn{stage: api.EpicWaiting, epic: api.Epic{EpicRow: api.EpicRow{Open: 1}},
			needs: needs(question), since: t1317},
			who: api.WhoYou, now: "1 question from review waits for your answer", next: "afm's drafter drafts the tickets once you answer",
			nextWho: api.WhoAFM, since: &t1317, link: api.NeedQuestion},
		{name: "waiting to draft", in: activityIn{stage: api.EpicWaiting, since: t1317},
			who: api.WhoYou, now: "every question is answered: start drafting on the epic's page",
			next: "afm's drafter drafts the tickets", nextWho: api.WhoAFM, since: &t1317, link: api.LinkEpic},
		{name: "drafting", in: activityIn{stage: api.EpicDrafting, epic: api.Epic{EpicRow: api.EpicRow{StartedAt: &t1317}}},
			who: api.WhoAFM, now: "afm's drafter is drafting the tickets", next: "you approve the drafts on the epic's page",
			nextWho: api.WhoYou, since: &t1317},
		{name: "drafts ready", in: activityIn{stage: api.EpicDraftsReady, needs: needs(approve), since: t1317},
			who: api.WhoYou, now: "4 drafts and changes wait for your approval", next: "afm creates the tickets in the tracker",
			nextWho: api.WhoAFM, since: &t1317, link: api.NeedApprove},
		{name: "tickets created, none", in: activityIn{stage: api.EpicTicketsCreated},
			who: api.WhoAFM, now: "no ticket was created: every draft was dropped",
			next: "afm reads each new version of the PRD", nextWho: api.WhoAFM},
		{name: "build options", in: activityIn{stage: api.EpicReadyToBuild, epic: api.Epic{EpicBuildState: api.EpicBuildState{ToBuild: []string{"T-1", "T-2"}}}},
			who: api.WhoYou, now: "2 tickets are ready to build: choose the build options and make the plan",
			next: "afm's architect plans the build, then you approve the plan", nextWho: api.WhoAFM, link: api.LinkEpic},
		{name: "planning", in: activityIn{stage: api.EpicPlanning, since: t1317,
			epic: api.Epic{EpicBuildState: api.EpicBuildState{ToBuild: make([]string, 12)}}},
			who: api.WhoAFM, now: "afm's architect is planning 12 tickets", next: "you approve the plan here",
			nextWho: api.WhoYou, since: &t1317},
		{name: "plan waiting", in: activityIn{stage: api.EpicPlanWaiting, needs: needs(plan), since: t1317},
			who: api.WhoYou, now: "run 7's plan waits for your approval", next: "afm builds the tickets once you approve",
			nextWho: api.WhoAFM, since: &t1317, link: api.NeedPlan},
		{name: "plan failed", in: activityIn{stage: api.EpicPlanFailed},
			who: api.WhoYou, now: "the plan failed: make it again on the epic's page",
			next: "afm's architect plans the build again", nextWho: api.WhoAFM, link: api.LinkEpic},
		{name: "building", in: activityIn{stage: api.EpicBuilding, build: building},
			who: api.WhoAFM, now: "afm's builders are building 2 tickets (T-1, T-2); 1 waits (T-3: waits for T-1); 1 merged",
			next: "afm opens a pull request for each ticket, for you to merge", nextWho: api.WhoAFM, since: &t1317},
		{name: "building, a question open", in: activityIn{stage: api.EpicBuilding, build: building, needs: needs(question)},
			who: api.WhoAFM, now: "afm's builders are building 2 tickets (T-1, T-2); 1 waits (T-3: waits for T-1); 1 merged",
			next: "you: Answer: REST or gRPC? (1 thing waits on you)", nextWho: api.WhoYou, since: &t1317, link: api.NeedQuestion},
		{name: "ready to merge", in: activityIn{stage: api.EpicBuilding, needs: needs(merge),
			build: &buildNow{run: store.Run{ID: 7, StartedAt: t1317}, tickets: []store.Ticket{{Key: "T-1", State: scheduler.StateReview}}}},
			who: api.WhoYou, now: "1 pull request is ready to merge", next: "afm marks the ticket done once it merges",
			nextWho: api.WhoAFM, link: api.NeedMerge},
		{name: "built", in: activityIn{stage: api.EpicBuilt, epic: api.Epic{EpicRow: api.EpicRow{Built: 4, Created: 4}}},
			who: api.WhoAFM, now: "every ticket is built (4 of 4)", next: "nothing: afm stops following the PRD", nextWho: api.WhoAFM},
		{name: "no run going", in: activityIn{stage: api.EpicNoRun, outcome: "2 merged, 1 stopped"},
			who: api.WhoAFM, now: "no run of it is going: 2 merged, 1 stopped", next: "nothing waits on you", nextWho: api.WhoAFM},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			a := nowNext(c.in)
			if a.Now.Text != c.now || a.Now.Who != c.who {
				t.Errorf("now = %s: %q; want %s: %q", a.Now.Who, a.Now.Text, c.who, c.now)
			}
			if a.Next.Text != c.next || a.Next.Who != c.nextWho {
				t.Errorf("next = %s: %q; want %s: %q", a.Next.Who, a.Next.Text, c.nextWho, c.next)
			}
			if !sameTime(a.Now.Since, c.since) {
				t.Errorf("since = %v; want %v", a.Now.Since, c.since)
			}
			if got := linkKind(a); got != c.link {
				t.Errorf("link = %q; want %q", got, c.link)
			}
		})
	}
}

// linkKind is the kind of the person's link, on Now or else on Next.
func linkKind(a api.Activity) string {
	for _, l := range []*api.NeedItem{a.Now.Link, a.Next.Link} {
		if l != nil {
			return l.Kind
		}
	}
	return ""
}

func sameTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

// An error afm hit shows in plain words, when it happened, and what afm
// does next: read the PRD again at a time, or wait for the person.
func TestActivityProblems(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		in    activityIn
		text  string
		then  string
		retry bool
	}{
		{name: "a failed PRD read",
			in:   activityIn{stage: api.EpicFailed, readError: "fetch: Could not resolve host: github.com", readAt: t1317, retryAt: t1400, loc: time.UTC},
			text: "afm could not read the PRD: fetch: Could not resolve host: github.com", then: "afm reads it again at 14:00", retry: true},
		{name: "a failed review",
			in:   activityIn{stage: api.EpicFailed, epic: api.Epic{EpicRow: api.EpicRow{Error: "agent quit", StartedAt: &t1317}}},
			text: "afm's work on the PRD failed: agent quit", then: "afm waits for you: start it again on the epic's page"},
		{name: "a failed plan",
			in:   activityIn{stage: api.EpicPlanFailed, epic: api.Epic{EpicBuildState: api.EpicBuildState{BuildError: "architect quit"}}, planAt: t1317},
			text: "the plan failed: architect quit", then: "afm waits for you: make the plan again on the epic's page"},
		{name: "a stalled ticket",
			in: activityIn{stage: api.EpicBuilding, build: &buildNow{run: store.Run{ID: 7}, tickets: []store.Ticket{
				{Key: "T-1", State: scheduler.StateStalled, Waits: "no progress for 30 minutes", UpdatedAt: t1317}}}},
			text: "T-1 stalled: no progress for 30 minutes", then: "afm waits for you: resume or drop it on its page"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			checkProblem(t, nowNext(c.in).Problem, c.text, c.then, c.retry)
		})
	}
	if p := nowNext(activityIn{stage: api.EpicBuilding}).Problem; p != nil {
		t.Errorf("problem with nothing wrong = %+v", p)
	}
}

// checkProblem checks p says text and then, happened at t1317, and has a
// retry time only when retry.
func checkProblem(t *testing.T, p *api.ActivityProblem, text, then string, retry bool) {
	t.Helper()
	if p == nil {
		t.Fatal("no problem shown")
	}
	if p.Text != text || p.Then != then {
		t.Errorf("problem = %q, then %q; want %q, then %q", p.Text, p.Then, text, then)
	}
	if p.At == nil || !p.At.Equal(t1317) {
		t.Errorf("at = %v; want %v", p.At, t1317)
	}
	if (p.RetryAt != nil) != retry {
		t.Errorf("retry at = %v; want one: %v", p.RetryAt, retry)
	}
}

// The feed is the latest steps across the run's tickets, newest first,
// each saying the ticket, the agent and what it did, at most feedSize.
func TestFeedIsNewestFirstAcrossTickets(t *testing.T) {
	t.Parallel()
	r := store.Run{ID: 7, StartedAt: t1317}
	var evs []store.Event
	for i := range feedSize + 2 {
		key := []string{"T-1", "T-2"}[i%2]
		evs = append(evs, store.Event{ID: int64(i + 1), RunID: 7, Kind: hub.EventReport, Subject: key,
			Body: `{"ticket":"` + key + `","args":{"status":"progress","summary":"tests pass"}}`, CreatedAt: t1317.Add(time.Duration(i) * time.Minute)})
	}
	// The run's own events, such as a resource sample, are no ticket's step.
	evs = append(evs, store.Event{ID: 99, RunID: 7, Kind: "resource_sampled", Subject: "run", CreatedAt: t1400})
	f := feed(r, []store.Ticket{{Key: "T-1"}, {Key: "T-2"}}, evs)
	if len(f) != feedSize {
		t.Fatalf("feed has %d steps; want %d", len(f), feedSize)
	}
	if !f[0].At.After(f[1].At) || f[0].Ticket != "T-2" || f[0].Run != 7 {
		t.Errorf("first step = %+v; want the newest, on T-2 in run 7", f[0])
	}
	if f[0].Agent == "" || strings.TrimSpace(f[0].Text) == "" {
		t.Errorf("step = %+v; want who and what", f[0])
	}
}
