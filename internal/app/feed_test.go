package app

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/disk"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/resources"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// everyKind is a server with an item of every kind its store can hold:
// a decision, a plan, pull requests ready to merge, waiting on approval
// and on their turn, a ticket behind a lease, held and stalled tickets, a
// question and a message, a stopped tracker filing, low disk, a ticket in
// no kept project's repo, a run over its usage limit and GitHub's
// allowance low. The rest (documents, red bases, answers not applied,
// stuck and circular pull requests) are TestFeedSaysEachKind's.
type everyKind struct {
	*backendFixture
	decision int64
	plan     store.Run
	question int64
	// notApplied is the answered decision of a run that ended before applying it.
	notApplied int64
}

func newEveryKind(t *testing.T) everyKind {
	t.Helper()
	f := newBackendFixture(t)
	f.prs.mu.Lock()
	f.prs.hangReads = true
	f.prs.mu.Unlock()
	f.b.prReads.wait = 20 * time.Millisecond
	approveFixturePlan(t, f)
	seedTickets(t, f)
	seedEvents(t, f)
	k := everyKind{backendFixture: f, question: seedMessages(t, f)}
	k.decision, k.plan = seedAsks(t, f)
	k.notApplied = seedNotApplied(t, f)
	seedLimits(t, f)
	return k
}

// seedTickets holds and stalls tickets, puts one behind a lease, and
// records pull requests waiting on approval, ready, and on their turn.
func seedTickets(t *testing.T, f *backendFixture) {
	t.Helper()
	ctx := context.Background()
	r := f.run.ID
	for _, tk := range []store.Ticket{
		{RunID: r, Key: "DEV-32", State: scheduler.StateHeld},
		{RunID: r, Key: "DEV-33", State: scheduler.StateStalled, Branch: "afm/dev-33"},
		{RunID: r, Key: "DEV-34", State: scheduler.StateReview, Branch: "afm/dev-34", PR: 11},
		{RunID: r, Key: "DEV-35", State: scheduler.StateBuilding, Waits: "waits for contract api, held by DEV-34"},
	} {
		if err := f.st.SaveTicket(ctx, tk); err != nil {
			t.Fatal(err)
		}
	}
	noteApproval(t, f.st, r, "DEV-28", 8, "https://github.com/o/r/pull/8")
	for _, w := range []struct {
		key       string
		pr        int
		kind, why string
	}{
		{"DEV-31", 10, store.PRWaitReady, "ready to merge"},
		{"DEV-34", 11, store.PRWaitCI, "waits its turn to merge (1 ahead)"},
	} {
		if _, err := f.st.NotePRWaitRead(ctx, r, w.key, w.pr, "sha", w.kind, w.why, store.PRRead{Title: "feat: " + w.key}); err != nil {
			t.Fatal(err)
		}
	}
}

// seedEvents records why DEV-32 is held and DEV-33 stalled, a stopped
// tracker filing, low disk, and DEV-40 waiting for disk.
func seedEvents(t *testing.T, f *backendFixture) {
	t.Helper()
	ctx := context.Background()
	r := f.run.ID
	sample, err := json.Marshal(resources.Sample{RunID: r, Machine: resources.Machine{
		Disk: &disk.Space{HostFree: 3 * disk.GB, DockerFree: 2 * disk.GB, Docker: true}}})
	if err != nil {
		t.Fatal(err)
	}
	low, _ := json.Marshal(map[string]string{"check": capacity.CheckDisk, "reason": "low disk: 2 GB free in Docker, under 20 GB"})
	for _, ev := range []store.Event{
		stallEv(t, "DEV-33", scheduler.EventStalled, map[string]any{"reason": "no report twice", "ref": "refs/afm/recovery/DEV-33/9"}),
		stallEv(t, "DEV-32", scheduler.EventStallHeld, map[string]any{"decision": "needs a person to pick the schema"}),
		{Kind: scheduler.EventTrackerFilingStopped, Subject: scheduler.TrackerFilingSubject},
		{Kind: resources.EventSampled, Subject: "run", Body: string(sample)},
		{Kind: scheduler.EventCapacityWaiting, Subject: "DEV-40", Body: string(low)},
	} {
		ev.RunID = r
		if _, err := f.st.AppendEvent(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
}

// seedMessages sends the operator a builder's question and the
// architect's message, and returns the question's id.
func seedMessages(t *testing.T, f *backendFixture) int64 {
	t.Helper()
	var question int64
	r := f.run.ID
	for _, m := range []store.Message{
		{RunID: r, From: "builder-DEV-29", To: operator, Kind: store.KindQuestion, Body: "which db?"},
		{RunID: r, From: "architect", To: operator, Kind: store.KindInfo, Body: "plan changed"},
	} {
		sent, err := f.st.SendMessage(context.Background(), m)
		if err != nil {
			t.Fatal(err)
		}
		if m.Kind == store.KindQuestion {
			question = sent.ID
		}
	}
	return question
}

// seedAsks files a decision about DEV-28 and a plan waiting for approval.
func seedAsks(t *testing.T, f *backendFixture) (int64, store.Run) {
	t.Helper()
	d, err := f.st.FilePersonDecision(context.Background(), store.PersonDecision{RunID: f.run.ID, Asker: "architect", Kind: store.PersonDecisionOperator,
		Question: "Which schema?", Tickets: []string{"DEV-28"}, Options: []string{"Keep it", "Change it"}, Recommended: 2, Reason: "the criteria say so"})
	if err != nil {
		t.Fatal(err)
	}
	return d.ID, plannedRun(t, f.st, "Next", plan.Ticket{Key: "DEV-50"}, plan.Ticket{Key: "DEV-51"}, plan.Ticket{Key: "DEV-52"})
}

// seedNotApplied answers a decision of the fixture's finished run, which
// ended before it applied the answer, and returns the decision's id.
func seedNotApplied(t *testing.T, f *backendFixture) int64 {
	t.Helper()
	ctx := context.Background()
	runs, err := f.st.ListRuns(ctx, "finished")
	if err != nil || len(runs) == 0 {
		t.Fatalf("the fixture's finished run: %v, %v", runs, err)
	}
	d, err := f.st.FilePersonDecision(ctx, store.PersonDecision{RunID: runs[0].ID, Asker: "architect", Kind: store.PersonDecisionOperator,
		Question: "Pick a db?", Tickets: []string{"DEV-9"}, Options: []string{"Postgres", "SQLite"}, Recommended: 1, Reason: "it is there"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.AnswerPersonDecision(ctx, d.ID, 1, "", "n"); err != nil {
		t.Fatal(err)
	}
	return d.ID
}

// seedLimits leaves DEV-70 in a repo no project holds, puts the run over
// its usage limit, and GitHub's allowance low.
func seedLimits(t *testing.T, f *backendFixture) {
	t.Helper()
	ctx := context.Background()
	if err := f.st.KeepUnplaced(ctx, store.Unplaced{Ticket: "DEV-70", Repo: "o/elsewhere", Epic: "Next", By: "n"}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetRunLimits(ctx, f.run.ID, 0.3, 0.9); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); f.b.planUsage.Reading().At.IsZero(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the plan usage was never read")
		}
	}
	pool, _ := lowPool(t)
	f.b.cfg.GitHub = pool
}

// approveFixturePlan approves the fixture run's plan, in which DEV-31 uses
// the contract DEV-28 writes, so what an item unblocks counts by it.
func approveFixturePlan(t *testing.T, f *backendFixture) {
	t.Helper()
	if err := f.st.ApprovePlan(context.Background(), f.run.ID, "n"); err != nil {
		t.Fatal(err)
	}
}

func feedKinds(f api.Feed) []string {
	var out []string
	for _, it := range f.Items {
		if !slices.Contains(out, it.Kind) {
			out = append(out, it.Kind)
		}
	}
	slices.Sort(out)
	return out
}

// afm inbox and the feed list the same things on a server with every kind
// present: each inbox item is one feed item, or (waiting on no person)
// one entry of what is merging, and nothing else is in either.
func TestFeedMatchesTheInboxWithEveryKindPresent(t *testing.T) {
	t.Parallel()
	k := newEveryKind(t)
	ctx := context.Background()
	inbox, err := k.b.Inbox(ctx, api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	f, err := k.b.Feed(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"answer_not_applied", "decision", "disk", "github_limit", "held", "low_disk", "merge", "message", "plan", "question",
		"review", "stalled", "tracker", "unplaced", "usage_limit"}
	if got := feedKinds(f); !slices.Equal(got, want) {
		t.Fatalf("feed kinds = %v, want %v", got, want)
	}
	var fromInbox, fromFeed []string
	for _, it := range inbox {
		fromInbox = append(fromInbox, api.FeedID(it))
	}
	for _, it := range f.Items {
		fromFeed = append(fromFeed, it.ID)
	}
	for _, m := range f.Merging {
		if m.Waits == "ci" || m.Waits == "order" {
			kind := "ci"
			if m.Ticket == "DEV-35" {
				kind = api.InboxLease
			}
			fromFeed = append(fromFeed, api.FeedID(api.InboxItem{Kind: kind, RunID: m.Run, Ticket: m.Ticket}))
		}
	}
	slices.Sort(fromInbox)
	slices.Sort(fromFeed)
	if !slices.Equal(fromInbox, fromFeed) {
		t.Fatalf("inbox ids = %v\nfeed ids  = %v\nwant the same", fromInbox, fromFeed)
	}
	if len(inbox) != len(fromFeed) {
		t.Errorf("inbox has %d items, the feed %d", len(inbox), len(fromFeed))
	}
}

// Each kind says its title, why, what it unblocks and since when, and
// offers what the CLI does for it.
func TestFeedSaysEachKind(t *testing.T) {
	t.Parallel()
	k := newEveryKind(t)
	f, err := k.b.Feed(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byKind := map[string]api.FeedItem{}
	for _, it := range f.Items {
		byKind[it.Kind] = it
	}
	for _, tc := range []kindWant{
		{"decision", "Which schema?", "1,2", 2, true, true},
		{"plan", "Approve run", "approve,reject,dismiss", 3, true, true},
		{"merge", "Merge DEV-31", "merge", 1, true, false},
		{"review", "Get DEV-28's pull request #8 approved", "ask", 2, true, true},
		{"held", "DEV-32 is held", "resume,dismiss", 1, true, true},
		{"stalled", "DEV-33 is stalled", "resume,dismiss", 1, true, true},
		{"question", "which db?", "reply", 1, true, true},
		{"message", "plan changed", "reply", 0, true, true},
		{"tracker", "Run ", "dismiss", 0, false, true},
		{"disk", "Disk:", "gc", 0, false, false},
		{"low_disk", "DEV-40 waits for disk space", "gc", 1, false, false},
		{"unplaced", "DEV-70 needs a project", "", 1, true, false},
		{"usage_limit", "Run ", "", 0, true, false},
		{"github_limit", "GitHub API limit low", "", 0, false, false},
		{"answer_not_applied", "Apply the answer to: Pick a db?", "applied", 1, true, true},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			it, ok := byKind[tc.kind]
			if !ok {
				t.Fatalf("no %s item in %v", tc.kind, feedKinds(f))
			}
			tc.check(t, it)
		})
	}
	checkDecisionAndMerges(t, f, byKind)
}

// kindWant is what a kind's item says: its title's start, its options'
// ids, what it unblocks, and whether it says since when and takes text.
type kindWant struct {
	kind, title, options string
	unblocks             int
	since, typed         bool
}

func (w kindWant) check(t *testing.T, it api.FeedItem) {
	t.Helper()
	if !strings.HasPrefix(it.Title, w.title) || strings.Contains(it.Title, "\n") {
		t.Errorf("title = %q, want one line starting %q", it.Title, w.title)
	}
	if it.Why == "" || it.Details == "" || it.ID == "" {
		t.Errorf("item = %+v, want an id, why and details", it)
	}
	var opts []string
	for _, o := range it.Options {
		opts = append(opts, o.ID)
	}
	if got := strings.Join(opts, ","); got != w.options {
		t.Errorf("options = %s, want %s", got, w.options)
	}
	if it.Unblocks != w.unblocks || (it.Since != nil) != w.since || it.Typed != w.typed {
		t.Errorf("unblocks %d, since %v, typed %v; want %d, set %v, %v", it.Unblocks, it.Since, it.Typed, w.unblocks, w.since, w.typed)
	}
}

// checkDecisionAndMerges checks the decision's recommended option, that a
// merge says it cannot be undone, and what is merging.
func checkDecisionAndMerges(t *testing.T, f api.Feed, byKind map[string]api.FeedItem) {
	t.Helper()
	d := byKind["decision"]
	if !d.Options[1].Recommended || d.Options[1].Why != "the criteria say so" || d.Options[0].Recommended || d.Epic != "AgenticForeman 0.1" {
		t.Errorf("decision = %+v, want option 2 recommended with afm's reason, in its run's epic", d)
	}
	if m := byKind["merge"]; m.Options[0].Undo {
		t.Errorf("merge option = %+v, want it to say it cannot be undone", m.Options[0])
	}
	var waits []string
	for _, m := range f.Merging {
		waits = append(waits, m.Ticket+" "+m.Waits)
	}
	slices.Sort(waits)
	if want := []string{"DEV-28 approval", "DEV-31 ready", "DEV-34 order", "DEV-35 order"}; !slices.Equal(waits, want) {
		t.Errorf("merging = %v, want %v", waits, want)
	}
}

// The kinds a store cannot easily hold here are said from their inbox
// items alone.
func TestFeedSaysTheNoticeKinds(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	approveFixturePlan(t, f)
	got, err := f.b.feedOf(context.Background(), []api.InboxItem{
		{Kind: api.InboxDocument, Subject: "Roles", Intake: 3, Text: "Roles has v1.8\n  take it in"},
		{Kind: api.InboxBaseRed, Subject: "o/r", Text: "o/r's main is red"},
		{Kind: api.InboxBaseCancelled, Subject: "o/r", Text: "o/r's main CI was cancelled"},
		{Kind: "stuck", RunID: f.run.ID, Ticket: "DEV-28", PR: 8, Reason: "GitHub refused", Text: "pull request #8 is stuck"},
		{Kind: "circular", RunID: f.run.ID, Ticket: "DEV-31", PR: 10, Reason: "a cycle", Text: "pull request #10 waits on a cycle"},
		{Kind: "some_new_kind", Text: "something new"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Items) != 6 {
		t.Fatalf("items = %+v", got.Items)
	}
	for _, it := range got.Items {
		if it.Title == "" || it.Why == "" || it.Options == nil || len(it.Options) != 0 {
			t.Errorf("%s = %+v, want a title, why, and no options", it.Kind, it)
		}
	}
	if got.Items[0].Title != "Roles has v1.8" || got.Items[3].Unblocks != 2 {
		t.Errorf("document title = %q, stuck unblocks = %d; want the first line and DEV-28 with DEV-31 behind it", got.Items[0].Title, got.Items[3].Unblocks)
	}
}

// A ticket whose repo a kept project holds now is afm's to route, so it is
// reported as resolved, not raised.
func TestFeedRoutesAnUnplacedTicketItsRepoNowHas(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	if _, err := f.b.CreateProject(ctx, api.Project{Name: "kept", Options: api.RunOptions{Repo: t.TempDir(), GitHubRepo: "o/kept"}}); err != nil {
		t.Fatal(err)
	}
	for _, u := range []store.Unplaced{{Ticket: "DEV-71", Repo: "o/kept"}, {Ticket: "DEV-72", Repo: "o/none"}} {
		if err := f.st.KeepUnplaced(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	got, err := f.b.Feed(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(got.Items, func(it api.FeedItem) bool { return it.Ticket == "DEV-71" }) ||
		!slices.ContainsFunc(got.Items, func(it api.FeedItem) bool { return it.Ticket == "DEV-72" }) {
		t.Errorf("items = %+v, want DEV-72 raised and DEV-71 not", got.Items)
	}
	if len(got.Resolved) != 1 || got.Resolved[0].Kind != "routed" || got.Resolved[0].Ticket != "DEV-71" {
		t.Errorf("resolved = %+v, want DEV-71 routed", got.Resolved)
	}
}
