package plan

import (
	"slices"
	"strings"
	"testing"
)

// recordPlan holds R-1 and R-2 apart on a migration order and lets R-3,
// R-4 and R-5 build together on the files of web.
func recordPlan() Plan {
	p := Derive([]Surface{
		{Name: "db", Paths: []string{"db/**"}, Owner: "db"},
		{Name: "web", Paths: []string{"web/**"}},
	}, []Ticket{
		{Key: "R-1", Produces: []string{"db"}},
		{Key: "R-2", Produces: []string{"db"}},
		{Key: "R-3", Produces: []string{"web"}},
		{Key: "R-4", Produces: []string{"web"}},
		{Key: "R-5", Produces: []string{"web"}},
	}, nil)
	p.SharedAppend = []string{"docs/**"}
	return p
}

func TestTheRunRecordListsHeldPairsThatNeverOverlappedAndFreePairsThatConflicted(t *testing.T) {
	t.Parallel()
	got := RecordPairs(recordPlan(), map[string]TicketChanges{
		"R-1": {Files: []string{"db/0001.sql", "docs/a.md"}},
		"R-2": {Files: []string{"db/0002.sql", "docs/a.md"}},
		"R-3": {Files: []string{"web/page.ts", "docs/b.md"}},
		"R-4": {Files: []string{"web/page.ts"}, Conflicts: []string{"web/page.ts"}},
		"R-5": {Files: []string{"docs/b.md"}, Conflicts: []string{"docs/b.md"}},
	})
	held := pairOf(got, "R-1", "R-2")
	if held == nil || !held.Held || held.Overlapped || held.Surface != "db" {
		t.Errorf("R-1 and R-2 = %+v, want held on db and never overlapping (a shared-append file aside)", held)
	}
	clash := pairOf(got, "R-3", "R-4")
	if clash == nil || clash.Held || !clash.Conflicted || clash.Resolved != ClashResolved || !slices.Equal(clash.Conflicts, []string{"web/page.ts"}) {
		t.Errorf("R-3 and R-4 = %+v, want a free pair that conflicted in web/page.ts and was resolved", clash)
	}
	docs := pairOf(got, "R-3", "R-5")
	if docs == nil || !docs.Conflicted || docs.Resolved != ClashSharedAppend {
		t.Errorf("R-3 and R-5 = %+v, want a conflict confined to a shared-append file", docs)
	}
	if p := pairOf(got, "R-4", "R-5"); p != nil {
		t.Errorf("R-4 and R-5 = %+v, want none: they changed no common file", p)
	}
}

func TestAnUnresolvedConflictIsRecordedAsHeldForTheOperator(t *testing.T) {
	t.Parallel()
	got := RecordPairs(recordPlan(), map[string]TicketChanges{
		"R-3": {Files: []string{"web/page.ts"}},
		"R-4": {Files: []string{"web/page.ts"}, Unresolved: []string{"web/page.ts"}},
	})
	if p := pairOf(got, "R-3", "R-4"); p == nil || p.Resolved != ClashUnresolved {
		t.Errorf("R-3 and R-4 = %+v, want the conflict held for the operator", p)
	}
}

func TestAHeldPairNotBothBuiltIsNotJudged(t *testing.T) {
	t.Parallel()
	got := RecordPairs(recordPlan(), map[string]TicketChanges{"R-1": {Files: []string{"db/0001.sql"}}})
	if len(got) != 0 {
		t.Errorf("record = %+v, want none: R-2 never built", got)
	}
}

func TestTheNextPlanDropsAHoldThatNeverPaidOffAndHoldsAMissedClash(t *testing.T) {
	t.Parallel()
	record := []PairOutcome{
		{Run: 4, Tickets: []string{"R-1", "R-2"}, Held: true, Hold: HoldConflict, Surface: "db"},
		{Run: 4, Tickets: []string{"R-3", "R-4"}, Conflicted: true, Resolved: ClashResolved, Conflicts: []string{"web/page.ts"}},
		{Run: 4, Tickets: []string{"R-3", "R-5"}, Conflicted: true, Resolved: ClashSharedAppend, Conflicts: []string{"docs/b.md"}},
		{Run: 4, Tickets: []string{"R-6", "R-7"}, Conflicted: true, Resolved: ClashResolved, Conflicts: []string{"lib/util.go"}},
	}
	surfaces := Learn([]Surface{
		{Name: "db", Paths: []string{"db/**"}, Owner: "db"},
		{Name: "web", Paths: []string{"web/**"}},
		{Name: "docs", Paths: []string{"docs/**"}},
	}, record)
	byName := map[string]Surface{}
	for _, s := range surfaces {
		byName[s.Name] = s
	}
	if db := byName["db"]; db.Exclusive() || !strings.Contains(db.Learned, "never overlapped") {
		t.Errorf("db = %+v, want its hold dropped: it never paid off", db)
	}
	if web := byName["web"]; !web.Exclusive() || !strings.Contains(web.Learned, "R-3 and R-4") {
		t.Errorf("web = %+v, want it held: R-3 and R-4 clashed there", web)
	}
	if docs := byName["docs"]; docs.Exclusive() {
		t.Errorf("docs = %+v, want no hold: its clash was in a shared-append file", docs)
	}
	util, ok := byName["lib/util.go"]
	if !ok || !util.Exclusive() || !slices.Equal(util.Paths, []string{"lib/util.go"}) {
		t.Errorf("surfaces = %+v, want a new held surface for lib/util.go, where a clash no surface covered happened", surfaces)
	}
	p := Derive(surfaces, []Ticket{{Key: "N-1", Produces: []string{"web"}}, {Key: "N-2", Produces: []string{"web"}}}, nil)
	if !p.Conflicts("N-1", "N-2") || !strings.Contains(p.ConflictSets[0].Why, "R-3 and R-4") {
		t.Errorf("conflict sets = %+v, want web held, saying the clash it learned from", p.ConflictSets)
	}
}

func TestAHoldThatOverlappedOnceIsKept(t *testing.T) {
	t.Parallel()
	surfaces := Learn([]Surface{{Name: "db", Paths: []string{"db/**"}, Owner: "db"}}, []PairOutcome{
		{Tickets: []string{"R-1", "R-2"}, Held: true, Hold: HoldConflict, Surface: "db"},
		{Tickets: []string{"R-8", "R-9"}, Held: true, Hold: HoldConflict, Surface: "db", Overlapped: true, Files: []string{"db/schema.sql"}},
	})
	if !surfaces[0].Exclusive() {
		t.Errorf("db = %+v, want it still held: one held pair did overlap", surfaces[0])
	}
}

func TestRecordTextShowsBothLists(t *testing.T) {
	t.Parallel()
	out := RecordText([]PairOutcome{
		{Tickets: []string{"R-1", "R-2"}, Held: true, Hold: HoldConflict, Surface: "db"},
		{Tickets: []string{"R-3", "R-4"}, Conflicted: true, Resolved: ClashResolved, Conflicts: []string{"web/page.ts"}},
	})
	for _, want := range []string{"Held apart", "R-1 and R-2 on db: never overlapped", "Built together", "R-3 and R-4: conflicted in web/page.ts, resolved"} {
		if !strings.Contains(out, want) {
			t.Errorf("text lacks %q:\n%s", want, out)
		}
	}
}

// DEV-374 was said to consume DEV-379's feed and its
// pull request changed none of the feed's paths. The record counts that
// claim as an over-claim, whether or not the writer built a pull request;
// a consumer that changed the feed's files is no over-claim.
func TestTheRunRecordCountsAConsumerThatNeverTouchedItsSurface(t *testing.T) {
	t.Parallel()
	p := Derive([]Surface{{Name: "api.operator-feed", Paths: []string{"internal/api/feed/"}, Design: true}}, operatorFeed(), nil)
	got := RecordPairs(p, map[string]TicketChanges{
		"DEV-374": {Files: []string{"web/inbox.go"}},
		"DEV-375": {Files: []string{"internal/api/feed/list.go"}},
	})
	over := pairOf(got, "DEV-374", "DEV-379")
	if over == nil || !over.Held || over.Hold != HoldContract || !over.OverClaim || over.Surface != "api.operator-feed" {
		t.Fatalf("DEV-374 and DEV-379 = %+v, want a contract hold counted as an over-claim", over)
	}
	if kept := pairOf(got, "DEV-375", "DEV-379"); kept != nil && kept.OverClaim {
		t.Errorf("DEV-375 and DEV-379 = %+v, want no over-claim: DEV-375 changed the feed", kept)
	}
	if made := OverClaims(got); made != 1 {
		t.Errorf("OverClaims = %d, want 1", made)
	}
	if text := RecordText(got); !strings.Contains(text, "DEV-374 and DEV-379 on api.operator-feed: over-claim, DEV-374 changed none of its paths") {
		t.Errorf("record text lacks the over-claim:\n%s", text)
	}
}

func pairOf(record []PairOutcome, a, b string) *PairOutcome {
	i := slices.IndexFunc(record, func(o PairOutcome) bool { return slices.Equal(o.Tickets, []string{a, b}) })
	if i < 0 {
		return nil
	}
	return &record[i]
}
