package app

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// contractCycle is the plan where DEV-28 and DEV-31 each use the contract
// the other writes, and DEV-32 is free of both.
func contractCycle(k string) plan.Ticket {
	t := plan.Ticket{Key: k}
	switch k {
	case "DEV-28":
		t.Produces, t.Consumes = []string{"statement"}, []string{"chargeback"}
	case "DEV-31":
		t.Produces, t.Consumes = []string{"chargeback"}, []string{"statement"}
	}
	return t
}

// lockedBuffer is a log the server's goroutines may write together.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p) //nolint:wrapcheck // a bytes.Buffer never fails
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// cycleFixture is the line of contractCycle, every contract frozen and
// DEV-28's pull request open, in build order DEV-28, DEV-31, DEV-32; afm's
// log is written to the buffer returned.
func cycleFixture(t *testing.T) (*hookFixture, *lockedBuffer) {
	t.Helper()
	h := planLineFixture(t, pack.MergeInOrder, contractCycle, map[string]bool{"statement": true, "chargeback": true},
		[]string{"DEV-28", "DEV-31", "DEV-32"})
	setTicket(t, h, store.Ticket{Key: "DEV-28", State: scheduler.StateReview, Branch: "afm/dev-28", PR: 8})
	logged := &lockedBuffer{}
	h.b.cfg.Log = slog.New(slog.NewTextHandler(logged, nil))
	return h, logged
}

const (
	cycleNext = "next in line: it and DEV-31 use each other's contracts; its CI passed on the current base, so it cannot " +
		"depend on DEV-31's unmerged code and merges first"
	cycleWaits = "ci: waits on DEV-28: they use each other's contracts, and DEV-28 merges first: " +
		"its CI passed on the current base and it is earlier in build order"
)

// In a contract cycle with both pull requests green on the current base,
// the one earlier in build order is next and merges, then the other is
// brought up to date and follows once green; the epic page and afm's log
// say the cycle and the choice.
func TestInOrderAContractCycleMergesTheEarlierGreenOneFirst(t *testing.T) {
	t.Parallel()
	h, logged := cycleFixture(t)
	ctx := context.Background()
	h.poll(t)
	wantLine(t, h.backendFixture, []int{8}, map[string]string{"DEV-31": cycleWaits, "DEV-32": "ci: waits its turn to merge (2 ahead)"})
	m, err := h.b.EpicMerges(ctx, fixtureEpic)
	if err != nil {
		t.Fatal(err)
	}
	if got := lineOf(m); !slices.Contains(got, "DEV-28: "+cycleNext) {
		t.Errorf("merge line = %q, want DEV-28 next for the cycle", got)
	}
	if log := logged.String(); !strings.Contains(log, "contract cycle in the merge line") || !strings.Contains(log, "first=DEV-28") {
		t.Errorf("log = %q, want the cycle and DEV-28 chosen", log)
	}

	h.prs.set(func(p *fakePRs) {
		p.approval = github.Approval{Approvers: []string{"ann"}}
		p.decisions[8] = "APPROVED"
		pr := p.pulls[8]
		pr.MergeState = "clean"
		p.pulls[8] = pr
	})
	if _, err := h.b.MergeEpicPR(ctx, fixtureEpic, "DEV-28", api.EpicMergeRequest{Confirm: true, By: "ann"}); err != nil {
		t.Fatalf("merge DEV-28: %v; it is green on main's tip", err)
	}
	if got := h.prs.updatesOf(); !slices.Equal(got, []string{"#10 at sha10"}) {
		t.Fatalf("branch updates after the merge %q, want #10, the other of the cycle", got)
	}
	h.prs.set(func(p *fakePRs) {
		p.approval = github.Approval{}
		pr := p.pulls[10]
		pr.HeadSHA = "sha10b"
		p.pulls[10] = pr
		p.contains["sha10b"] = []string{"msha8"}
	})
	h.poll(t)
	if got := readiedOf(h.backendFixture); !slices.Equal(got, []int{8, 10}) {
		t.Fatalf("#10 green on the new base: marked ready %v, want #10 next", got)
	}
}

// A contract cycle where neither is green on the current base waits and
// says so, and the free one behind goes; where only the later one is
// green, it goes first and the earlier one says it waits on it.
func TestInOrderAContractCycleWithoutAGreenOneWaits(t *testing.T) {
	t.Parallel()
	const neither = "ci: waits on %s, which writes the %s contract it uses: they use each other's contracts, " +
		"so the first of them whose CI passes on the current base merges first"
	tests := []struct {
		name    string
		running []string
		readied []int
		waits   map[string]string
	}{
		{name: "neither green", running: []string{"sha8", "sha10"}, readied: []int{11}, waits: map[string]string{
			"DEV-28": fmt.Sprintf(neither, "DEV-31", "chargeback"),
			"DEV-31": fmt.Sprintf(neither, "DEV-28", "statement"),
		}},
		{name: "only the later one green", running: []string{"sha8"}, readied: []int{10}, waits: map[string]string{
			"DEV-28": "ci: waits on DEV-31: they use each other's contracts, and DEV-31 merges first: its CI passed on the current base",
			"DEV-32": "ci: waits its turn to merge (2 ahead)",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h, _ := cycleFixture(t)
			h.prs.set(func(p *fakePRs) {
				p.checks = map[string]github.Checks{}
				for _, sha := range tt.running {
					p.checks[sha] = github.Checks{Total: 2, Pending: 1}
				}
			})
			h.poll(t)
			wantLine(t, h.backendFixture, tt.readied, tt.waits)
		})
	}
}

// Of a contract cycle, one stepped out of the line for a fix round while
// the other went green. The green one is not held by the one in its fix
// round: it is brought up to date, marked ready once its CI passes on the
// current base, and afm merge takes it.
func TestInOrderAContractCycleMergesTheOneGreenWhileTheOtherIsInAFixRound(t *testing.T) {
	t.Parallel()
	h, _ := cycleFixture(t)
	ctx := context.Background()
	setTicket(t, h, store.Ticket{Key: "DEV-28", State: scheduler.StateBuilding, Waits: "fix round 2", Branch: "afm/dev-28", PR: 8})
	// main moved on while they built, so DEV-31's CI is not on its tip yet.
	h.prs.set(func(p *fakePRs) { p.tips["main"] = "t2" })
	h.poll(t)
	if got := h.prs.updatesOf(); !slices.Equal(got, []string{"#10 at sha10"}) {
		t.Fatalf("branch updates %q, want #10 brought up to date: its partner is in a fix round", got)
	}
	h.prs.set(func(p *fakePRs) {
		pr := p.pulls[10]
		pr.HeadSHA = "sha10b"
		p.pulls[10] = pr
		p.contains["sha10b"] = []string{"t2"}
	})
	h.poll(t)
	if got := readiedOf(h.backendFixture); !slices.Equal(got, []int{10}) {
		t.Fatalf("marked ready %v, want #10, green on the current base", got)
	}
	h.prs.set(func(p *fakePRs) {
		p.approval = github.Approval{Approvers: []string{"ann"}}
		p.decisions[10] = "APPROVED"
		pr := p.pulls[10]
		pr.Draft, pr.MergeState = false, "clean"
		p.pulls[10] = pr
	})
	if _, err := h.b.MergeEpicPR(ctx, fixtureEpic, "DEV-31", api.EpicMergeRequest{Confirm: true, By: "ann"}); err != nil {
		t.Fatalf("merge DEV-31: %v; it is green on main's tip and DEV-28 is in a fix round", err)
	}
}

// Under update_branch on_conflict, of a contract cycle one is approved and
// green on its head, behind main with no conflict, while the other builds a
// fix round with its pull request open, or has pushed its fix and waits for
// its CI. The green one is not brought up to date, which on_conflict never
// does for a clean branch: it counts as green as it is, is marked ready and
// merges, and the other waits on it.
func TestOnConflictAContractCycleMergesTheGreenOneBehindItsBase(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		partner store.Ticket
		waits   string
	}{
		{name: "partner in a fix round", partner: store.Ticket{State: scheduler.StateBuilding, Waits: "fix round 2"}},
		{name: "partner's CI running after its fix", partner: store.Ticket{State: scheduler.StateReview},
			waits: "ci: waits on DEV-31: they use each other's contracts, and DEV-31 merges first: " +
				"its CI passed and it merges cleanly into the current base"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := onConflictCycle(t, tt.partner)
			h.poll(t)
			if got := readiedOf(h.backendFixture); !slices.Equal(got, []int{10}) {
				t.Fatalf("marked ready %v, want #10: green on its head and clean against main", got)
			}
			if r := reasons(t, h.backendFixture); tt.waits != "" && r["DEV-28"] != tt.waits {
				t.Errorf("DEV-28 = %q, want %q", r["DEV-28"], tt.waits)
			}
			approveCleanDEV31(h)
			if _, err := h.b.MergeEpicPR(context.Background(), fixtureEpic, "DEV-31", api.EpicMergeRequest{Confirm: true, By: "ann"}); err != nil {
				t.Fatalf("merge DEV-31: %v; it is green, approved and clean", err)
			}
			if got := h.prs.updatesOf(); len(got) != 0 {
				t.Errorf("branch updates %q, want none under on_conflict", got)
			}
		})
	}
}

// onConflictCycle is cycleFixture under update_branch on_conflict with DEV-28
// as partner says, its CI running, and main moved on with other merges, so
// DEV-31's head lacks its tip but merges cleanly.
func onConflictCycle(t *testing.T, partner store.Ticket) *hookFixture {
	t.Helper()
	h, _ := cycleFixture(t)
	h.b.cfg.Pack.Review.UpdateBranch = pack.UpdateOnConflict
	partner.Key, partner.Branch, partner.PR = "DEV-28", "afm/dev-28", 8
	setTicket(t, h, partner)
	h.prs.set(func(p *fakePRs) {
		p.tips["main"] = "t3"
		p.checks = map[string]github.Checks{"sha8": {Total: 2, Pending: 1}}
		pr := p.pulls[10]
		pr.MergeState = "clean"
		p.pulls[10] = pr
	})
	return h
}

// approveCleanDEV31 has a person approve DEV-31's pull request, which
// GitHub says merges cleanly.
func approveCleanDEV31(h *hookFixture) {
	h.prs.set(func(p *fakePRs) {
		p.approval = github.Approval{Approvers: []string{"ann"}}
		p.decisions[10] = "APPROVED"
		pr := p.pulls[10]
		pr.MergeState = "clean"
		p.pulls[10] = pr
	})
}
