//go:build epic

package epicflow

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// planTheBuild builds the epic with the kept project's two repos, as the
// epic page's Build does, and waits for its plan.
func (f *flow) planTheBuild() {
	f.t.Helper()
	f.must(http.MethodPost, "/epics/"+epicKey+"/build", map[string]any{"project": "shop", "builders": 12, "by": "pat"}, nil)
	f.waitFor("the build's plan", func() (bool, error) {
		e := f.epic()
		if e.BuildError != "" {
			f.t.Fatalf("the build failed: %s\n%s", e.BuildError, f.describe())
		}
		f.run = e.BuildRun
		return e.BuildRun != 0 && e.PlanState == api.PlanWaiting, nil
	})
}

// checkThePlanHasTheShape checks the plan holds what once stalled a real epic, so
// the flow tests that shape and not an easier one.
func (f *flow) checkThePlanHasTheShape(keys map[string]string) {
	f.t.Helper()
	var p api.PlanView
	f.must(http.MethodGet, "/runs/"+itoa(f.run)+"/plan", nil, &p)
	if len(p.Tickets) != len(epicTickets) {
		f.t.Fatalf("the plan has %d tickets, want %d\n%s", len(p.Tickets), len(epicTickets), f.describe())
	}
	bases := map[string]string{}
	for _, r := range p.RepoDetails {
		bases[r.Repo] = r.Base
	}
	if bases[apiRepo] != apiBase || bases[webRepo] != webBase {
		f.t.Errorf("the plan's bases = %v, want %s on %s and %s on %s", bases, apiRepo, apiBase, webRepo, webBase)
	}
	// The loop of two contracts is a contract cycle; the loop of a
	// contract and a tracker blocker shows in the two tickets' waits.
	if !slices.ContainsFunc(p.ContractCycles, func(c string) bool {
		return strings.HasPrefix(c, keys["D1"]+" and "+keys["D2"]+" write contracts for each other")
	}) {
		f.t.Errorf("the plan has contract cycles %q, want %s and %s's", p.ContractCycles, keys["D1"], keys["D2"])
	}
	if !slices.ContainsFunc(p.ConflictSets, func(c api.ConflictSet) bool {
		return sameKeys(c.Tickets, keys["D3"], keys["D4"])
	}) {
		f.t.Errorf("the plan's conflict sets %+v hold no set of %s and %s", p.ConflictSets, keys["D3"], keys["D4"])
	}
	byKey := map[string]api.PlanTicket{}
	for _, pt := range p.Tickets {
		byKey[pt.Key] = pt
	}
	f.checkWaits(byKey, keys)
}

func (f *flow) checkWaits(byKey map[string]api.PlanTicket, keys map[string]string) {
	f.t.Helper()
	for _, c := range []struct{ waiter, on, kind string }{
		{"D2", "D1", "contract"}, {"D1", "D2", "contract"}, {"D7", "D1", "contract"}, {"D9", "D8", "contract"},
		{"D8", "D9", "blocker"}, {"D10", "D3", "blocker"}, {"D12", "D7", "blocker"},
	} {
		pt := byKey[keys[c.waiter]]
		if !slices.ContainsFunc(pt.Waits, func(w string) bool {
			return strings.Contains(w, keys[c.on]) && strings.Contains(w, "(a "+c.kind+")")
		}) {
			f.t.Errorf("%s (%s) waits %q, want a %s wait on %s", pt.Key, ticketByID(c.waiter).title, pt.Waits, c.kind, keys[c.on])
		}
	}
	// The additive overlap: both add to api.handlers, neither waits.
	for _, id := range []string{"D5", "D6"} {
		pt := byKey[keys[id]]
		if !slices.ContainsFunc(pt.Produces, func(s string) bool { return strings.HasSuffix(s, "api.handlers") }) || len(pt.Waits) > 0 {
			f.t.Errorf("%s (%s) produces %q and waits %q, want it adding to api.handlers with no wait", pt.Key,
				ticketByID(id).title, pt.Produces, pt.Waits)
		}
	}
}

func sameKeys(got []string, want ...string) bool {
	a, b := slices.Clone(got), slices.Clone(want)
	sort.Strings(a)
	sort.Strings(b)
	return slices.Equal(a, b)
}

// approveThePlanAndHangUp approves the plan as a browser that gives up
// once the approval is written, while the server starts the run; the run
// must still start and keep its options.
func (f *flow) approveThePlanAndHangUp() {
	f.t.Helper()
	err := f.w.hangUpOnce(f.ctx, f.t, "/runs/"+itoa(f.run)+"/plan/approve", map[string]any{"by": "pat"})
	if !errors.Is(err, context.Canceled) {
		f.t.Fatalf("approve the plan and hang up: %v, want the request given up\n%s", err, f.describe())
	}
	f.waitFor("the approved plan's run running", func() (bool, error) {
		var p api.PlanView
		if err := f.w.call(f.ctx, http.MethodGet, "/runs/"+itoa(f.run)+"/plan", nil, &p); err != nil {
			return false, err
		}
		return p.State == api.PlanApproved && f.runState() == "running", nil
	})
}

// mergeAsTheyAreReady merges each pull request Ready to merge offers, as
// the person who approves them does, until want are merged. Nobody is to
// be asked anything on the way.
func (f *flow) mergeAsTheyAreReady(want int) {
	f.t.Helper()
	f.waitFor(fmt.Sprintf("%d pull requests merged", want), func() (bool, error) {
		f.noPersonAsked()
		f.stillBuilding()
		var m api.EpicMerges
		if err := f.w.call(f.ctx, http.MethodGet, "/epics/"+epicKey+"/merges", nil, &m); err != nil {
			return false, err
		}
		for _, pr := range m.PRs {
			if !pr.Ready {
				continue
			}
			if err := f.w.call(f.ctx, http.MethodPost, "/epics/"+epicKey+"/merges/"+pr.Ticket,
				map[string]any{"confirm": true, "by": "pat"}, nil); err != nil {
				f.t.Logf("merge %s: %v", pr.Ticket, err)
			}
		}
		return len(f.merged()) >= want, nil
	})
}

// noPersonAsked fails the flow at once when afm asks a person anything
// after the review's question.
func (f *flow) noPersonAsked() {
	f.t.Helper()
	var open []api.PersonDecision
	if err := f.w.call(f.ctx, http.MethodGet, "/decisions/open", nil, &open); err != nil {
		return
	}
	if len(open) > 0 {
		f.t.Fatalf("afm asked a person: %+v\n%s", open, f.describe())
	}
}

// stillBuilding fails the flow at once when the epic's run stopped
// building on its own: a start that failed, or a run back to planned.
func (f *flow) stillBuilding() {
	f.t.Helper()
	e := f.epic()
	if e.BuildError != "" || e.BuildRunState == "planned" {
		f.t.Fatalf("the epic's run %d is %s, not building: %s\n%s", e.BuildRun, e.BuildRunState, e.BuildError, f.describe())
	}
}

// merged are the pull requests merged on the fake GitHub.
func (f *flow) merged() []ghPR {
	var st ghState
	_ = readJSON(filepath.Join(f.w.ghDir, "state.json"), &st)
	var out []ghPR
	for _, p := range st.PRs {
		if p.State == "merged" {
			out = append(out, p)
		}
	}
	return out
}

func (f *flow) runState() string {
	var s api.Status
	f.must(http.MethodGet, "/runs/"+itoa(f.run), nil, &s)
	return s.Run.State
}

// stopAndContinue stops the run in the middle, as a person does with afm
// stop, and continues it, as afm run --continue does.
func (f *flow) stopAndContinue() {
	f.t.Helper()
	f.must(http.MethodPost, "/runs/"+itoa(f.run)+"/stop", map[string]any{}, nil)
	f.waitFor("the run stopped", func() (bool, error) { return f.runState() == "stopped", nil })
	f.must(http.MethodPost, "/runs/"+itoa(f.run)+"/continue", map[string]any{}, nil)
	f.waitFor("the run running again", func() (bool, error) { return f.runState() == "running", nil })
}

// checkEveryTicketMerged checks each ticket is done in the tracker, its
// pull request merged into its repo's base, and its work on that base.
func (f *flow) checkEveryTicketMerged(keys map[string]string) {
	f.t.Helper()
	f.waitFor("every ticket done", func() (bool, error) {
		for _, k := range keys {
			if frontMatter(readTicket(f.t, f.w, k), "status") != "Done" {
				return false, nil
			}
		}
		return true, nil
	})
	merged := f.merged()
	for _, et := range epicTickets {
		key := keys[et.id]
		base := map[string]string{apiRepo: apiBase, webRepo: webBase}[et.repo]
		i := slices.IndexFunc(merged, func(p ghPR) bool { return strings.Contains(p.Head, strings.ToLower(key)+"-") })
		if i < 0 {
			f.t.Errorf("%s (%s) has no merged pull request", key, et.title)
			continue
		}
		if p := merged[i]; p.Repo != et.repo || p.Base != base {
			f.t.Errorf("%s merged into %s %s, want %s %s", key, p.Repo, p.Base, et.repo, base)
		}
		file := base + ":work/" + strings.ToLower(key) + ".md"
		if _, err := gitOut("", "--git-dir", f.w.remotes[et.repo], "cat-file", "-e", file); err != nil {
			f.t.Errorf("%s's work is not on %s's %s: %v", key, et.repo, base, err)
		}
	}
}

// checkNoContractWaitLinked checks the tracker holds only the blockers the
// drafts asked for: afm wrote no blocks link for a contract wait, which
// would make it a wait for merge.
func (f *flow) checkNoContractWaitLinked(keys map[string]string) {
	f.t.Helper()
	for _, et := range epicTickets {
		var want []string
		for _, d := range et.dependsOn {
			want = append(want, keys[d])
		}
		got := frontMatter(readTicket(f.t, f.w, keys[et.id]), "blocked_by")
		var gotKeys []string
		for _, k := range strings.Split(got, ",") {
			if k = strings.TrimSpace(k); k != "" {
				gotKeys = append(gotKeys, k)
			}
		}
		if !sameKeys(gotKeys, want...) {
			f.t.Errorf("%s (%s) is blocked in the tracker by %q, want only %q", keys[et.id], et.title, gotKeys, want)
		}
	}
}
