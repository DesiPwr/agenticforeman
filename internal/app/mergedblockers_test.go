package app

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/store/storetest"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// describedTickets are tickets the tracker has, by key, with their
// descriptions.
type describedTickets map[string]string

func (d describedTickets) Get(_ context.Context, key string) (tracker.Ticket, error) {
	desc, ok := d[key]
	if !ok {
		return tracker.Ticket{}, fmt.Errorf("no ticket %s: %w", key, store.ErrNotFound)
	}
	return tracker.Ticket{Key: key, Description: desc}, nil
}

// XY-4018 was built by another Mac's afm and merged by hand; this server
// never recorded it. Its pull request is found by a head branch carrying
// its key, merged into the repo's base.
func TestABlockerMergedOnGitHubIsFoundByItsBranch(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 17, 16, 40, 0, 0, time.UTC)
	merged := github.MergedPull{Number: 679, URL: "https://github.com/acme/web/pull/679", Head: "afm/xy-4018-fix-it", Base: "main",
		MergeCommit: "abc123", MergedAt: at}
	cases := []struct {
		name    string
		repo    string // the waiting ticket's, empty for the run's own
		found   map[string][]github.MergedPull
		desc    string // the blocker's description
		built   string // the repo a run of this server built the blocker in
		want    scheduler.BlockerPR
		ok      bool
		lookups []string // repos searched
	}{
		{name: "merged, the tracker still not done", found: map[string][]github.MergedPull{"acme/web": {merged}},
			want: scheduler.BlockerPR{Key: "XY-4018", Repo: "acme/web", PR: 679, State: "MERGED", MergeCommit: "abc123", URL: merged.URL},
			ok:   true, lookups: []string{"acme/web"}},
		{name: "closed without merging", found: map[string][]github.MergedPull{"acme/web": {{Number: 680, Head: "afm/xy-4018-again", Base: "main"}}},
			lookups: []string{"acme/web"}},
		{name: "a branch naming a different key, the title naming this one", found: map[string][]github.MergedPull{"acme/web": {
			{Number: 681, Title: "fix: it (XY-4018)", Head: "afm/xy-40180-other", Base: "main", MergeCommit: "d1", MergedAt: at},
			{Number: 682, Head: "afm/xy-4019-other", Base: "main", MergeCommit: "d2", MergedAt: at},
		}}, lookups: []string{"acme/web"}},
		{name: "merged into another branch", found: map[string][]github.MergedPull{"acme/web": {
			{Number: 683, Head: "afm/xy-4018-fix", Base: "release", MergeCommit: "d3", MergedAt: at}}}, lookups: []string{"acme/web"}},
		{name: "its description names another repo the project holds", desc: "Repo: orbit\n",
			found: map[string][]github.MergedPull{"acme/orbit": {{Number: 9, URL: "u9", Head: "afm/xy-4018", Base: "develop", MergeCommit: "g1", MergedAt: at}}},
			want:  scheduler.BlockerPR{Key: "XY-4018", Repo: "acme/orbit", PR: 9, State: "MERGED", MergeCommit: "g1", URL: "u9"},
			ok:    true, lookups: []string{"acme/orbit"}},
		{name: "built by this server in another repo the project holds", built: "acme/orbit",
			found: map[string][]github.MergedPull{"acme/orbit": {{Number: 9, URL: "u9", Head: "afm/xy-4018", Base: "develop", MergeCommit: "g1", MergedAt: at}}},
			want:  scheduler.BlockerPR{Key: "XY-4018", Repo: "acme/orbit", PR: 9, State: "MERGED", MergeCommit: "g1", URL: "u9"},
			ok:    true, lookups: []string{"acme/orbit"}},
		{name: "its description names a repo the project does not hold", desc: "Repo: acme/elsewhere\n",
			found: map[string][]github.MergedPull{"acme/web": {merged}}},
		{name: "a waiting ticket in another repo looks there", repo: "acme/orbit",
			found: map[string][]github.MergedPull{"acme/web": {merged}}, lookups: []string{"acme/orbit"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			st := storetest.Open(t)
			if c.built != "" {
				runOfTicket(t, st, c.built, store.Ticket{Key: "XY-4018", State: scheduler.StateReview, PR: 9})
			}
			var looked []string
			m := mergedBlockers{
				st: st, tr: describedTickets{"XY-4018": c.desc}, main: "acme/web",
				bases: map[string]string{"acme/web": "main", "acme/orbit": "develop"},
				open: func(repo string) (mergeFinder, error) {
					looked = append(looked, repo)
					return &fakeMerges{repo: repo, found: map[string][]github.MergedPull{"search XY-4018": c.found[repo]}}, nil
				},
			}
			got, ok, err := m.MergedBlocker(context.Background(), c.repo, "XY-4018")
			if err != nil {
				t.Fatalf("MergedBlocker: %v", err)
			}
			if ok != c.ok || got != c.want {
				t.Errorf("MergedBlocker = %+v, %v; want %+v, %v", got, ok, c.want, c.ok)
			}
			if !slices.Equal(looked, c.lookups) {
				t.Errorf("searched %q, want %q", looked, c.lookups)
			}
		})
	}
}
