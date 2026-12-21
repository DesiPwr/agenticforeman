package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// lineFixture is the hook fixture with three green drafts into main in one
// repo: DEV-28's #8, DEV-31's #10 and DEV-32's #11, in that build order,
// each changing files of its own and waiting on its first review. order is
// the pack's merge order; deps are each ticket's blockers in the plan.
func lineFixture(t *testing.T, order string, deps map[string][]string) *hookFixture {
	t.Helper()
	return planLineFixture(t, order, func(k string) plan.Ticket { return plan.Ticket{Key: k, DependsOn: deps[k]} }, nil, nil)
}

// planLineFixture is lineFixture with each ticket's plan entry from ticket,
// the contracts frozen, and the plan's build order set to buildOrder when
// it is given.
func planLineFixture(t *testing.T, order string, ticket func(string) plan.Ticket, frozen map[string]bool, buildOrder []string) *hookFixture {
	t.Helper()
	h := newHookFixture(t)
	ctx := context.Background()
	for _, tk := range []store.Ticket{
		{RunID: h.run.ID, Key: "DEV-31", State: scheduler.StateReview, Branch: "afm/dev-31", PR: 10},
		{RunID: h.run.ID, Key: "DEV-32", State: scheduler.StateReview, Branch: "afm/dev-32", PR: 11},
	} {
		if err := h.st.SaveTicket(ctx, tk); err != nil {
			t.Fatal(err)
		}
	}
	var tickets []plan.Ticket
	for _, k := range []string{"DEV-28", "DEV-31", "DEV-32"} {
		tickets = append(tickets, ticket(k))
	}
	p := plan.Derive(nil, tickets, frozen)
	if buildOrder != nil {
		p.Order = buildOrder
	}
	body, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.st.SavePlan(ctx, h.run.ID, string(body)); err != nil {
		t.Fatal(err)
	}
	if err := h.st.ApprovePlan(ctx, h.run.ID, "naresh"); err != nil {
		t.Fatal(err)
	}
	h.prs.set(func(p *fakePRs) {
		p.files = map[int][]string{}
		p.tips = map[string]string{"main": "t1"}
		p.contains = map[string][]string{}
		for _, n := range []int{8, 10, 11} {
			sha := fmt.Sprintf("sha%d", n)
			p.pulls[n] = github.Pull{Number: n, State: github.Open, Draft: true, HeadSHA: sha, BaseRef: "main", Author: "afm-bot",
				URL: fmt.Sprintf("https://github.com/o/r/pull/%d", n), MergeState: "draft"}
			p.files[n] = []string{fmt.Sprintf("f%d.go", n)}
			p.contains[sha] = []string{"t1"}
			if p.decisions == nil {
				p.decisions = map[int]string{}
			}
			p.decisions[n] = "REVIEW_REQUIRED"
		}
	})
	h.b.cfg.Pack.Review.MergeOrder = order
	return h
}

// reasons are the inbox's reasons for the line's tickets, by key.
func reasons(t *testing.T, f *backendFixture) map[string]string {
	t.Helper()
	items, err := f.b.Inbox(context.Background(), api.RunRef(f.run.ID))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, it := range items {
		if it.Ticket != "" {
			out[it.Ticket] = it.Kind + ": " + it.Reason
		}
	}
	return out
}

func readiedOf(f *backendFixture) []int {
	readied, _ := f.prs.marks()
	return readied
}

// With in_order only the first green pull request in build order is marked
// ready and posted for approval; the others stay drafts saying how many go
// before them, and none is brought up to date.
func TestInOrderOnlyTheFirstGreenPullRequestIsReadyAndAsked(t *testing.T) {
	t.Parallel()
	h := lineFixture(t, pack.MergeInOrder, nil)
	sent := h.poll(t)
	if got := readiedOf(h.backendFixture); !slices.Equal(got, []int{8}) {
		t.Fatalf("marked ready %v, want only #8", got)
	}
	if len(sent) != 1 || !strings.Contains(sent[0], "DEV-28") {
		t.Fatalf("posted %q, want only DEV-28 asked for approval", sent)
	}
	r := reasons(t, h.backendFixture)
	if r["DEV-31"] != "ci: waits its turn to merge (1 ahead)" || r["DEV-32"] != "ci: waits its turn to merge (2 ahead)" {
		t.Errorf("inbox reasons = %q, want DEV-31 1 ahead and DEV-32 2 ahead", r)
	}
	if !strings.HasPrefix(r["DEV-28"], "review: ") {
		t.Errorf("DEV-28 = %q, want it waiting on review", r["DEV-28"])
	}
	if sent = h.poll(t); len(sent) != 1 || len(readiedOf(h.backendFixture)) != 1 {
		t.Errorf("polled again: posted %q, readied %v; want no more", sent, readiedOf(h.backendFixture))
	}
	if got := h.prs.updatesOf(); len(got) != 0 {
		t.Errorf("branch updates %q, want none: all hold main's tip", got)
	}
}

// After the first merges, only the second is brought up to date; once its
// CI passes on the new base it is marked ready and asked, and the third
// still waits its turn.
func TestInOrderTheNextIsUpdatedRecheckedThenAskedAfterTheFirstMerges(t *testing.T) {
	t.Parallel()
	h := lineFixture(t, pack.MergeInOrder, nil)
	ctx := context.Background()
	h.poll(t)
	// A person approves #8 and merges it; GitHub moves main to msha8.
	h.prs.set(func(p *fakePRs) {
		p.approval = github.Approval{Approvers: []string{"ann"}}
		p.decisions[8] = "APPROVED"
		pr := p.pulls[8]
		pr.MergeState = "clean"
		p.pulls[8] = pr
	})
	if _, err := h.b.MergeEpicPR(ctx, fixtureEpic, "DEV-28", api.EpicMergeRequest{Confirm: true, By: "ann"}); err != nil {
		t.Fatal(err)
	}
	if got := h.prs.updatesOf(); !slices.Equal(got, []string{"#10 at sha10"}) {
		t.Fatalf("branch updates after the merge %q, want only #10, the next in line", got)
	}
	h.prs.set(func(p *fakePRs) { p.approval = github.Approval{} })
	h.poll(t)
	if got := readiedOf(h.backendFixture); !slices.Equal(got, []int{8}) {
		t.Fatalf("#10 behind main: marked ready %v, want no more", got)
	}

	// GitHub merges main into #10; its CI runs, then passes.
	h.prs.set(func(p *fakePRs) {
		pr := p.pulls[10]
		pr.HeadSHA = "sha10b"
		p.pulls[10] = pr
		p.contains["sha10b"] = []string{"msha8"}
		p.checks = map[string]github.Checks{"sha10b": {Total: 2, Pending: 1}}
	})
	h.poll(t)
	if got := readiedOf(h.backendFixture); !slices.Equal(got, []int{8}) {
		t.Fatalf("CI running on #10's new head: marked ready %v, want no more", got)
	}
	h.prs.set(func(p *fakePRs) { p.checks = nil })
	sent := h.poll(t)
	if got := readiedOf(h.backendFixture); !slices.Equal(got, []int{8, 10}) {
		t.Fatalf("#10 green on the new base: marked ready %v, want #10 next", got)
	}
	if len(sent) != 2 || !strings.Contains(sent[1], "DEV-31") {
		t.Errorf("posted %q, want DEV-31 asked second", sent)
	}
	if r := reasons(t, h.backendFixture); r["DEV-32"] != "ci: waits its turn to merge (1 ahead)" {
		t.Errorf("DEV-32 = %q, want it 1 ahead", r["DEV-32"])
	}
	if got := h.prs.updatesOf(); len(got) != 1 {
		t.Errorf("branch updates %q, want #11 left until its turn", got)
	}
}

// A held first pull request steps out of the line: one behind it that does
// not build on it goes ahead, so one stuck ticket never stops the line; one
// that builds on it waits and names it. A file it shares with the
// held one does not hold it back either.
func TestInOrderAHeldFirstPullRequestStepsOut(t *testing.T) {
	t.Parallel()
	const out = "ci: waits on DEV-28 (#8 open on GitHub), which stepped out of the merge line (held: waits on a person): "
	tests := []struct {
		name    string
		deps    map[string][]string
		overlap bool // DEV-31 changes DEV-28's file
		readied []int
		waits   map[string]string
	}{
		{name: "the next is free", readied: []int{10}, waits: map[string]string{"DEV-32": "ci: waits its turn to merge (1 ahead)"}},
		{name: "the next shares a file, the third is free", overlap: true, readied: []int{10},
			waits: map[string]string{"DEV-32": "ci: waits its turn to merge (1 ahead)"}},
		{name: "the next shares a file, the third builds on the held one", overlap: true, deps: map[string][]string{"DEV-32": {"DEV-28"}},
			readied: []int{10}, waits: map[string]string{"DEV-32": out + "it builds on DEV-28"}},
		{name: "the next builds on the held one, the third is free", deps: map[string][]string{"DEV-31": {"DEV-28"}}, readied: []int{11},
			waits: map[string]string{"DEV-31": out + "it builds on DEV-28"}},
		{name: "a blocker merged long ago", deps: map[string][]string{"DEV-31": {"DEV-30"}}, readied: []int{10}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := lineFixture(t, pack.MergeInOrder, tt.deps)
			setTicket(t, h, store.Ticket{Key: "DEV-28", State: scheduler.StateHeld, Waits: "waits on a person", Branch: "afm/dev-28", PR: 8})
			if tt.overlap {
				h.prs.set(func(p *fakePRs) { p.files[10] = []string{"f8.go"} })
			}
			h.poll(t)
			wantLine(t, h.backendFixture, tt.readied, tt.waits)
		})
	}
}

// setTicket saves tk in the fixture's run.
func setTicket(t *testing.T, h *hookFixture, tk store.Ticket) {
	t.Helper()
	tk.RunID = h.run.ID
	if err := h.st.SaveTicket(context.Background(), tk); err != nil {
		t.Fatal(err)
	}
}

// Every way a first ticket stops moving toward merge steps it out of the
// line, and the independent one behind it is next: held for afm, stalled,
// queued without a pull request behind its blockers, a pull request whose
// CI failed, and one waiting on a person's decision.
func TestInOrderATicketNotMovingStepsOut(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		tk    store.Ticket
		setup func(*testing.T, *hookFixture)
		why   string
	}{
		{name: "held for afm", tk: store.Ticket{State: scheduler.StateHeld, Waits: "Docker's daemon was out of reach", PR: 8},
			why: "held: Docker's daemon was out of reach"},
		{name: "stalled", tk: store.Ticket{State: scheduler.StateStalled, PR: 8}, why: "stalled"},
		{name: "queued, not built", tk: store.Ticket{State: scheduler.StateQueued, Waits: "waits for its blocker XY-4169, XY-4170"},
			why: "queued: waits for its blocker XY-4169, XY-4170"},
		{name: "CI failed", tk: store.Ticket{State: scheduler.StateReview, PR: 8}, why: "CI failed: test",
			setup: func(_ *testing.T, h *hookFixture) {
				h.setChecks("sha8", github.Checks{Total: 2, Failing: []string{"test"}})
			}},
		{name: "waits on a decision", tk: store.Ticket{State: scheduler.StateReview, PR: 8}, setup: fileDecision, why: "waits on decision 1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := lineFixture(t, pack.MergeInOrder, nil)
			tt.tk.Key, tt.tk.Branch = "DEV-28", "afm/dev-28"
			setTicket(t, h, tt.tk)
			if tt.setup != nil {
				tt.setup(t, h)
			}
			h.poll(t)
			wantLine(t, h.backendFixture, []int{10}, map[string]string{"DEV-32": "ci: waits its turn to merge (1 ahead)"})
			m, err := h.b.EpicMerges(context.Background(), fixtureEpic)
			if err != nil {
				t.Fatal(err)
			}
			if got := lineOf(m); !slices.Contains(got, "DEV-28: stepped out of the merge line: "+tt.why) {
				t.Errorf("merge line = %q, want DEV-28 stepped out: %s", got, tt.why)
			}
		})
	}
}

// fileDecision files an open decision that holds DEV-28.
func fileDecision(t *testing.T, h *hookFixture) {
	t.Helper()
	if _, err := h.st.FilePersonDecision(context.Background(), store.PersonDecision{RunID: h.run.ID, Asker: "architect",
		Question: "Which table?", Tickets: []string{"DEV-28"}, Hold: []string{"DEV-28"}, Options: []string{"a", "b"},
		Recommended: 1, Reason: "simpler"}); err != nil {
		t.Fatal(err)
	}
}

// lineOf is the epic's merge line as Ready to merge shows it: each pull
// request's turn, then each ticket that stepped out and why.
func lineOf(m api.EpicMerges) []string {
	var out []string
	for _, p := range m.PRs {
		out = append(out, p.Ticket+": "+p.Line)
	}
	for _, s := range m.SteppedOut {
		out = append(out, s.Ticket+": stepped out of the merge line: "+s.Why)
	}
	return out
}

// A held first pull request steps out, and the second, independent one is
// brought up to date, asked for approval once green, and merged.
func TestInOrderTheOneBehindAHeldPullRequestIsUpdatedAskedAndMerged(t *testing.T) {
	t.Parallel()
	h := lineFixture(t, pack.MergeInOrder, nil)
	setTicket(t, h, store.Ticket{Key: "DEV-28", State: scheduler.StateHeld, Waits: "waits on a person", Branch: "afm/dev-28", PR: 8})
	// main moved on while they built.
	h.prs.set(func(p *fakePRs) { p.tips["main"] = "t2" })
	h.poll(t)
	if got := h.prs.updatesOf(); !slices.Equal(got, []string{"#10 at sha10"}) {
		t.Fatalf("branch updates %q, want only #10, next behind the held one", got)
	}
	h.prs.set(func(p *fakePRs) {
		pr := p.pulls[10]
		pr.HeadSHA = "sha10b"
		p.pulls[10] = pr
		p.contains["sha10b"] = []string{"t2"}
	})
	sent := h.poll(t)
	if got := readiedOf(h.backendFixture); !slices.Equal(got, []int{10}) {
		t.Fatalf("marked ready %v, want #10", got)
	}
	if len(sent) != 1 || !strings.Contains(sent[0], "DEV-31") {
		t.Fatalf("posted %q, want DEV-31 asked for approval", sent)
	}
	h.prs.set(func(p *fakePRs) {
		p.approval = github.Approval{Approvers: []string{"ann"}}
		p.decisions[10] = "APPROVED"
		pr := p.pulls[10]
		pr.Draft, pr.MergeState = false, "clean"
		p.pulls[10] = pr
	})
	if _, err := h.b.MergeEpicPR(context.Background(), fixtureEpic, "DEV-31", api.EpicMergeRequest{Confirm: true, By: "ann"}); err != nil {
		t.Fatal(err)
	}
	h.prs.mu.Lock()
	defer h.prs.mu.Unlock()
	if !slices.Equal(h.prs.merges, []int{10}) {
		t.Errorf("merged %v, want #10", h.prs.merges)
	}
}

// A pull request that uses a contract the held one writes builds on it, so
// it waits and names it.
func TestInOrderAPullRequestOnAHeldOnesContractWaits(t *testing.T) {
	t.Parallel()
	h := planLineFixture(t, pack.MergeInOrder, func(k string) plan.Ticket {
		switch k {
		case "DEV-28":
			return plan.Ticket{Key: k, Produces: []string{"orders-api"}}
		case "DEV-31":
			return plan.Ticket{Key: k, Consumes: []string{"orders-api"}}
		}
		return plan.Ticket{Key: k}
	}, map[string]bool{"orders-api": true}, nil)
	setTicket(t, h, store.Ticket{Key: "DEV-28", State: scheduler.StateHeld, Waits: "waits on a person", Branch: "afm/dev-28", PR: 8})
	h.poll(t)
	wantLine(t, h.backendFixture, []int{11}, map[string]string{
		"DEV-31": "ci: waits on DEV-28 (#8 open on GitHub), which stepped out of the merge line (held: waits on a person): it uses the orders-api contract DEV-28 writes",
	})
}

// chargeback is the plan where DEV-28 uses the chargeback contract DEV-31
// writes, and DEV-32 is blocked by DEV-28; deps adds more blockers.
func chargeback(deps map[string][]string) func(string) plan.Ticket {
	return func(k string) plan.Ticket {
		t := plan.Ticket{Key: k, DependsOn: deps[k]}
		switch k {
		case "DEV-28":
			t.Consumes = []string{"chargeback"}
		case "DEV-31":
			t.Produces = []string{"chargeback"}
		case "DEV-32":
			t.DependsOn = append(t.DependsOn, "DEV-28")
		}
		return t
	}
}

// A producer and its consumer both open: the producer goes first in the
// line, though the build order put the consumer first, and the consumer
// waits naming it, so afm merge never refuses the next in line for an
// unmerged producer.
func TestInOrderTheProducerGoesBeforeItsConsumer(t *testing.T) {
	t.Parallel()
	h := planLineFixture(t, pack.MergeInOrder, chargeback(nil), map[string]bool{"chargeback": true}, []string{"DEV-28", "DEV-31", "DEV-32"})
	setTicket(t, h, store.Ticket{Key: "DEV-28", State: scheduler.StateReview, Branch: "afm/dev-28", PR: 8})
	h.poll(t)
	wantLine(t, h.backendFixture, []int{10}, map[string]string{
		"DEV-28": "ci: waits on DEV-31 (#10 open on GitHub), which writes the chargeback contract it uses: it merges after it",
		"DEV-32": "ci: waits on DEV-28 (#8 open on GitHub), which blocks it: it merges after it",
	})
	m, err := h.b.EpicMerges(context.Background(), fixtureEpic)
	if err != nil {
		t.Fatal(err)
	}
	if got := lineOf(m); !slices.Contains(got, "DEV-31: next in line") {
		t.Errorf("merge line = %q, want DEV-31, the producer, next", got)
	}
}

// The producer moves up the line ahead of its consumer, not just ahead of
// those that wait on it: a free pull request built between them waits its
// turn behind both.
func TestInOrderTheProducerMovesUpTheLine(t *testing.T) {
	t.Parallel()
	free := func(k string) plan.Ticket {
		t := chargeback(nil)(k)
		if k == "DEV-32" {
			t.DependsOn = nil
		}
		return t
	}
	h := planLineFixture(t, pack.MergeInOrder, free, map[string]bool{"chargeback": true}, []string{"DEV-28", "DEV-32", "DEV-31"})
	setTicket(t, h, store.Ticket{Key: "DEV-28", State: scheduler.StateReview, Branch: "afm/dev-28", PR: 8})
	h.poll(t)
	wantLine(t, h.backendFixture, []int{10}, map[string]string{
		"DEV-28": "ci: waits on DEV-31 (#10 open on GitHub), which writes the chargeback contract it uses: it merges after it",
		"DEV-32": "ci: waits its turn to merge (2 ahead)",
	})
}

// Whatever the build order, the next in line is never a pull request afm
// merge would refuse for an unmerged producer or blocker, and the line
// moves: the producer is next. Producers that use each other's contracts
// can never merge first, so both wait and the free one behind them goes.
func TestInOrderNoBuildOrderDeadlocksTheLine(t *testing.T) {
	t.Parallel()
	cycle := map[string][]string{"DEV-31": {"DEV-28"}}
	orders := [][]string{
		{"DEV-28", "DEV-31", "DEV-32"}, {"DEV-28", "DEV-32", "DEV-31"}, {"DEV-31", "DEV-28", "DEV-32"},
		{"DEV-31", "DEV-32", "DEV-28"}, {"DEV-32", "DEV-28", "DEV-31"}, {"DEV-32", "DEV-31", "DEV-28"},
	}
	for _, order := range orders {
		for _, tt := range []struct {
			name    string
			deps    map[string][]string
			readied []int
		}{
			{name: "chain", readied: []int{10}},
			{name: "cycle", deps: cycle, readied: nil},
		} {
			t.Run(tt.name+" "+strings.Join(order, ","), func(t *testing.T) {
				t.Parallel()
				ticket := chargeback(tt.deps)
				if tt.deps != nil {
					// DEV-32 is free of the cycle, so it may go.
					ticket = func(k string) plan.Ticket {
						t := chargeback(tt.deps)(k)
						if k == "DEV-32" {
							t.DependsOn = nil
						}
						return t
					}
					tt.readied = []int{11}
				}
				h := planLineFixture(t, pack.MergeInOrder, ticket, map[string]bool{"chargeback": true}, order)
				setTicket(t, h, store.Ticket{Key: "DEV-28", State: scheduler.StateReview, Branch: "afm/dev-28", PR: 8})
				h.poll(t)
				wantLine(t, h.backendFixture, tt.readied, nil)
			})
		}
	}
}

// When the held one moves again it rejoins the line in build order: it is
// next, and the one that went ahead waits its turn behind it.
func TestInOrderAHeldPullRequestRejoinsInBuildOrder(t *testing.T) {
	t.Parallel()
	h := lineFixture(t, pack.MergeInOrder, nil)
	setTicket(t, h, store.Ticket{Key: "DEV-28", State: scheduler.StateHeld, Waits: "waits on a person", Branch: "afm/dev-28", PR: 8})
	h.poll(t)
	setTicket(t, h, store.Ticket{Key: "DEV-28", State: scheduler.StateReview, Branch: "afm/dev-28", PR: 8})
	h.poll(t)
	wantLine(t, h.backendFixture, []int{10, 8}, map[string]string{
		"DEV-31": "ci: waits its turn to merge (1 ahead)", "DEV-32": "ci: waits its turn to merge (2 ahead)",
	})
	m, err := h.b.EpicMerges(context.Background(), fixtureEpic)
	if err != nil {
		t.Fatal(err)
	}
	got := lineOf(m)
	if len(got) == 0 || got[0] != "DEV-28: next in line" || slices.ContainsFunc(m.SteppedOut, func(s api.LineStep) bool { return s.Ticket == "DEV-28" }) {
		t.Errorf("merge line = %q, want DEV-28 next and not stepped out", got)
	}
}

// wantLine fails unless the pull requests marked ready are readied and the
// inbox gives each ticket in waits its reason.
func wantLine(t *testing.T, f *backendFixture, readied []int, waits map[string]string) {
	t.Helper()
	if got := readiedOf(f); !slices.Equal(got, readied) {
		t.Errorf("marked ready %v, want %v", got, readied)
	}
	r := reasons(t, f)
	for k, want := range waits {
		if r[k] != want {
			t.Errorf("%s = %q, want %q", k, r[k], want)
		}
	}
}

// With merge_order any, or none set, every green pull request is marked
// ready and asked at once.
func TestMergeOrderAnyAsksEveryGreenPullRequest(t *testing.T) {
	t.Parallel()
	for _, order := range []string{"", pack.MergeAny} {
		t.Run("order "+order, func(t *testing.T) {
			t.Parallel()
			h := lineFixture(t, order, nil)
			sent := h.poll(t)
			got := readiedOf(h.backendFixture)
			slices.Sort(got)
			if !slices.Equal(got, []int{8, 10, 11}) || len(sent) != 3 {
				t.Fatalf("marked ready %v, posted %q; want all three", got, sent)
			}
			wantNoLine(t, h.backendFixture)
		})
	}
}

// wantNoLine fails if the inbox or Ready to merge says any turn.
func wantNoLine(t *testing.T, f *backendFixture) {
	t.Helper()
	for k, why := range reasons(t, f) {
		if strings.Contains(why, "turn") {
			t.Errorf("%s = %q, want no turn", k, why)
		}
	}
	m, err := f.b.EpicMerges(context.Background(), fixtureEpic)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range m.PRs {
		if p.Line != "" {
			t.Errorf("%s line = %q, want none", p.Ticket, p.Line)
		}
	}
}

// A repo with a merge queue keeps its pull requests in order itself, so
// in_order is treated as any there, and afm says so once.
func TestAMergeQueueTurnsInOrderIntoAny(t *testing.T) {
	t.Parallel()
	h := lineFixture(t, pack.MergeInOrder, nil)
	var logged lockedLog
	h.b.cfg.Log = slog.New(slog.NewTextHandler(&logged, nil))
	h.prs.set(func(p *fakePRs) { p.queues = map[string]bool{"main": true} })
	h.poll(t)
	h.poll(t)
	got := readiedOf(h.backendFixture)
	slices.Sort(got)
	if !slices.Equal(got, []int{8, 10, 11}) {
		t.Errorf("marked ready %v, want all three", got)
	}
	if n := strings.Count(logged.String(), "merge queue"); n != 1 {
		t.Errorf("logged the merge queue %d times, want once:\n%s", n, logged.String())
	}
}

// The epic's Ready to merge shows the line in order, each pull request
// saying its turn.
func TestTheEpicPageShowsTheMergeLine(t *testing.T) {
	t.Parallel()
	h := lineFixture(t, pack.MergeInOrder, nil)
	h.poll(t)
	m, err := h.b.EpicMerges(context.Background(), fixtureEpic)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range m.PRs {
		got = append(got, p.Ticket+": "+p.Line)
	}
	want := []string{"DEV-28: next in line", "DEV-31: waits its turn to merge (1 ahead)", "DEV-32: waits its turn to merge (2 ahead)"}
	if !slices.Equal(got, want) {
		t.Errorf("merge line = %q, want %q", got, want)
	}
}
