package app

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// runAfmMerge runs `afm merge --yes <args>` against f's backend through a
// real API server, and returns its exit code, stdout and stderr.
func runAfmMerge(t *testing.T, f *backendFixture, args ...string) (int, string, string) {
	t.Helper()
	return runAfm(t, f.b, append([]string{"merge", "--yes"}, args...)...)
}

// mergeEvents are the kinds and bodies of the merge events afm recorded on
// key, oldest first.
func mergeEvents(t *testing.T, f *backendFixture, key string) []store.Event {
	t.Helper()
	evs, err := f.st.ListSubjectEvents(context.Background(), f.run.ID, key,
		EventOperatorMergeRequested, EventOperatorMerged, EventOperatorMergeRefused, EventOperatorMergeUnknown)
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

func kindsOf(evs []store.Event) []string {
	var out []string
	for _, e := range evs {
		out = append(out, e.Kind)
	}
	return out
}

// afm merge says what it did: Merged, with the commit, only for a merge it
// made, and otherwise the reason it read at that moment, with an event on
// the ticket for the request and its outcome.
func TestAfmMergeReportsWhatItDid(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		key     string
		setup   func(f *backendFixture)
		code    int
		out     string // on stdout when it merges, stderr when not
		kinds   []string
		outcome string // in the last event's body
	}{
		{
			name: "a merge that succeeds", key: "DEV-28",
			code: 0, out: "Merged DEV-28: u8 as mh8",
			kinds:   []string{EventOperatorMergeRequested, EventOperatorMerged},
			outcome: "as mh8",
		},
		{
			name: "a pull request merged before the call", key: "DEV-28",
			setup: func(f *backendFixture) {
				f.prs.set(func(p *fakePRs) {
					p.pulls[8] = github.Pull{Number: 8, State: github.Merged, HeadSHA: "h8", MergeCommit: "c0", URL: "u8"}
				})
			},
			code: 1, out: "already merged",
			kinds:   []string{EventOperatorMergeRequested, EventOperatorMergeRefused},
			outcome: "already merged",
		},
		{
			name: "a refusal for merge order", key: "DEV-31",
			code: 1, out: "DEV-28 produces api and has not merged",
			kinds:   []string{EventOperatorMergeRequested, EventOperatorMergeRefused},
			outcome: "DEV-28 produces api and has not merged",
		},
		{
			name: "a second call after afm merged it", key: "DEV-28",
			setup: func(f *backendFixture) {
				f.event(t, EventOperatorMergeRequested, "DEV-28", "asked to merge #8 by naresh")
				f.prs.set(func(p *fakePRs) {
					p.pulls[8] = github.Pull{Number: 8, State: github.Merged, HeadSHA: "h8", MergeCommit: "mh8", URL: "u8"}
				})
			},
			code: 0, out: "Merged DEV-28: u8 as mh8",
			kinds:   []string{EventOperatorMergeRequested, EventOperatorMergeRequested, EventOperatorMerged},
			outcome: "as mh8",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := mergeFixture(t)
			if tc.setup != nil {
				tc.setup(f)
			}
			code, out, errOut := runAfmMerge(t, f, tc.key)
			wantSaid(t, code, out, errOut, tc.code, tc.out)
			evs := mergeEvents(t, f, tc.key)
			if !slices.Equal(kindsOf(evs), tc.kinds) || !strings.Contains(evs[len(evs)-1].Body, tc.outcome) {
				t.Fatalf("events = %+v; want %v, the last saying %q", evs, tc.kinds, tc.outcome)
			}
		})
	}
}

// wantSaid wants afm merge to exit with code, saying want on stdout when it
// succeeds and on stderr when not, and already merged only where want does.
func wantSaid(t *testing.T, code int, out, errOut string, wantCode int, want string) {
	t.Helper()
	said := errOut
	if wantCode == 0 {
		said = out
	}
	if code != wantCode || !strings.Contains(said, want) {
		t.Fatalf("afm merge = exit %d, stdout %q, stderr %q; want exit %d saying %q", code, out, errOut, wantCode, want)
	}
	if strings.Contains(errOut, "already merged") != strings.Contains(want, "already merged") {
		t.Errorf("stderr %q says already merged where GitHub does not", errOut)
	}
}

// laggingPRs is fakePRs whose GitHub accepts a merge but reads the pull
// request open for the next lag reads, as GitHub's state can lag a merge.
type laggingPRs struct {
	*fakePRs
	lagMu sync.Mutex
	lag   int
	after int // reads it lags after a merge
}

func (l *laggingPRs) Merge(ctx context.Context, n int, method, sha, subject string) (string, error) {
	c, err := l.fakePRs.Merge(ctx, n, method, sha, subject)
	l.lagMu.Lock()
	l.lag = l.after
	l.lagMu.Unlock()
	return c, err
}

func (l *laggingPRs) Pull(ctx context.Context, n int) (github.Pull, error) {
	p, err := l.fakePRs.Pull(ctx, n)
	l.lagMu.Lock()
	defer l.lagMu.Unlock()
	if l.lag > 0 {
		l.lag--
		p.State, p.MergeCommit = github.Open, ""
	}
	return p, err
}

// A merge GitHub accepted but still reads open after afm's read-back is not
// a refusal: it is recorded as unknown, and the next afm merge, finding it
// merged, says Merged.
func TestAMergeGitHubAcceptedButReadsOpenIsAfmsOnTheNextCall(t *testing.T) {
	t.Parallel()
	f := mergeFixture(t)
	// The merge reads it back ten times, all open.
	lagging := &laggingPRs{fakePRs: f.prs, after: 10}
	f.b.cfg.PRs = func(string) (pullRequests, error) { return lagging, nil }

	code, out, errOut := runAfmMerge(t, f, "DEV-28")
	if code == 0 || !strings.Contains(errOut, "GitHub accepted the merge") {
		t.Fatalf("first afm merge = exit %d, stdout %q, stderr %q; want it to say GitHub accepted the merge", code, out, errOut)
	}
	if got := kindsOf(mergeEvents(t, f, "DEV-28")); !slices.Equal(got, []string{EventOperatorMergeRequested, EventOperatorMergeUnknown}) {
		t.Fatalf("events after the first call = %v; want requested, then unknown, not refused", got)
	}

	code, out, errOut = runAfmMerge(t, f, "DEV-28")
	wantSaid(t, code, out, errOut, 0, "Merged DEV-28: u8 as mh8")
	want := []string{EventOperatorMergeRequested, EventOperatorMergeUnknown, EventOperatorMergeRequested, EventOperatorMerged}
	if got := kindsOf(mergeEvents(t, f, "DEV-28")); !slices.Equal(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
}

// A ticket of a run's other repo is merged in its own repo: the run's repo
// has a pull request of the same number, long merged, which afm must not
// read as this one.
func TestAfmMergeReadsTheTicketsOwnRepo(t *testing.T) {
	t.Parallel()
	f := mergeFixture(t)
	ctx := context.Background()
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: "DEV-28", State: "review", Branch: "afm/dev-28", PR: 8, Repo: "o/web"}); err != nil {
		t.Fatal(err)
	}
	runs := newFakePRs()
	runs.pulls[8] = github.Pull{Number: 8, State: github.Merged, HeadSHA: "x8", MergeCommit: "old", URL: "r8"}
	f.b.cfg.PRs = func(repo string) (pullRequests, error) {
		if repo == "o/web" {
			return f.prs, nil
		}
		return runs, nil
	}
	code, out, errOut := runAfmMerge(t, f, "DEV-28")
	if code != 0 || !strings.Contains(out, "Merged DEV-28: u8 as mh8") {
		t.Fatalf("afm merge = exit %d, stdout %q, stderr %q; want o/web's #8 merged", code, out, errOut)
	}
	if !slices.Equal(f.prs.merges, []int{8}) || len(runs.merges) != 0 {
		t.Fatalf("merged o/web %v, run's repo %v; want only o/web's #8", f.prs.merges, runs.merges)
	}
}
