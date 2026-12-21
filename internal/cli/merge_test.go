package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// apiBackend's pull request is always ready, so afm merge reaches its
// confirm.
func (b *apiBackend) MergeCheck(_ context.Context, r api.RunRef, key, repo string) (api.MergePR, error) {
	return api.MergePR{Ticket: key, Repo: "o/r", PR: 4, Ready: true}, b.record("check %s %s %s", r, key, repo)
}

func (b *apiBackend) EpicMerges(_ context.Context, epic string) (api.EpicMerges, error) {
	return api.EpicMerges{Epic: epic}, b.record("list %s", epic)
}

func (b *apiBackend) MergeEpicPR(_ context.Context, epic, key string, _ api.EpicMergeRequest) (api.MergeResult, error) {
	return api.MergeResult{Ticket: key}, b.record("merge %s %s", epic, key)
}

func (b *apiBackend) MergeEpicReady(_ context.Context, epic string, _ api.EpicMergeAllRequest) (api.EpicMergeAll, error) {
	return api.EpicMergeAll{Epic: epic}, b.record("merge all %s", epic)
}

// mergeAPI is apiBackend that can also list and check pull requests to
// merge. notReady are the tickets whose pull request is not ready, and
// failAt the one merge all stops at.
type mergeAPI struct {
	apiBackend
	notReady map[string]bool
	failAt   string
	// drafts are the tickets whose pull request is a draft afm marks ready
	// when asked to merge it.
	drafts map[string]bool
	// inLine puts the pull requests in a merge line with DEV-0 stepped out
	// of it.
	inLine bool
}

func (b *mergeAPI) pr(key string, pr, order int) api.MergePR {
	p := api.MergePR{Ticket: key, Repo: "o/r", PR: pr, Title: "Title of " + key, URL: "u", Ready: true, Order: order}
	if b.drafts[key] {
		p.Ready, p.Waits, p.MarksReady = false, []string{"still a draft"}, true
	}
	if b.notReady[key] {
		p.Ready, p.Waits, p.Doing, p.MarksReady = false, append(p.Waits, "behind its base"), "base merge: afm merges the base in", false
	}
	return p
}

// Merge refuses an unconfirmed merge, as the server does one whose pull
// request is still not ready.
func (b *mergeAPI) Merge(ctx context.Context, r api.RunRef, key string, o api.MergeOptions) (api.MergeResult, error) {
	if !o.Unconfirmed {
		return b.apiBackend.Merge(ctx, r, key, o)
	}
	return api.MergeResult{}, errors.Join(fmt.Errorf("%w: refused by the server", api.ErrConflict),
		b.record("merge %s %s unconfirmed", r, key))
}

func (b *mergeAPI) MergeCheck(_ context.Context, r api.RunRef, key, repo string) (api.MergePR, error) {
	return b.pr(key, 4, 0), b.record("check %s %s %s", r, key, repo)
}

func (b *mergeAPI) EpicMerges(_ context.Context, epic string) (api.EpicMerges, error) {
	out := api.EpicMerges{Epic: epic, PRs: []api.MergePR{b.pr("DEV-1", 4, 1), b.pr("DEV-2", 5, 2), b.pr("DEV-3", 6, 3)}}
	for i, p := range out.PRs {
		if p.Ready {
			out.Ready++
		}
		if b.inLine {
			out.PRs[i].Line = []string{"next in line", "waits on DEV-0, which stepped out of the merge line (held): it builds on DEV-0",
				"waits its turn to merge (1 ahead)"}[i]
		}
	}
	if b.inLine {
		out.SteppedOut = []api.LineStep{{Ticket: "DEV-0", Repo: "o/r", PR: 3, Why: "held: waits on a person"}}
	}
	return out, b.record("list %s", epic)
}

func (b *mergeAPI) MergeEpicPR(_ context.Context, epic, key string, _ api.EpicMergeRequest) (api.MergeResult, error) {
	return api.MergeResult{Ticket: key}, b.record("merge %s %s", epic, key)
}

func (b *mergeAPI) MergeEpicReady(_ context.Context, epic string, o api.EpicMergeAllRequest) (api.EpicMergeAll, error) {
	out := api.EpicMergeAll{Epic: epic}
	for i, k := range o.Tickets {
		if k == b.failAt {
			out.Failed, out.Reason, out.Left = k, "conflict: GitHub refused", o.Tickets[i+1:]
			break
		}
		out.Merged = append(out.Merged, api.MergeResult{Ticket: k, URL: "u-" + k, Commit: "c-" + k})
	}
	return out, b.record("merge all %s %s %s %v", epic, strings.Join(o.Tickets, ","), o.By, o.Confirm)
}

func TestMergeAsksToConfirmFirst(t *testing.T) {
	tests := []struct {
		name  string
		args  []string
		stdin string
		calls []string
		out   string
	}{
		{name: "yes", args: []string{"merge", "DEV-1"}, stdin: "y\n",
			calls: []string{"check latest DEV-1 ", "merge latest DEV-1   naresh"}, out: "Merged DEV-1: https://github.com/o/r/pull/4 as abc."},
		{name: "no", args: []string{"merge", "DEV-1"}, stdin: "n\n",
			calls: []string{"check latest DEV-1 "}, out: "Not merged."},
		{name: "no answer", args: []string{"merge", "DEV-1"},
			calls: []string{"check latest DEV-1 "}, out: "Not merged."},
		{name: "--yes is the confirm", args: []string{"merge", "--yes", "--github-repo", "o/r", "--method", "merge", "DEV-1"},
			calls: []string{"check latest DEV-1 o/r", "merge latest DEV-1 o/r merge naresh"}, out: "Merged DEV-1"},
		{name: "a run", args: []string{"merge", "DEV-1", "--run", "4", "--yes"},
			calls: []string{"check 4 DEV-1 ", "merge 4 DEV-1   naresh"}, out: "Merged DEV-1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls, stdout := runMerge(t, tt.args, tt.stdin)
			if !slices.Equal(calls, tt.calls) {
				t.Fatalf("API calls = %q, want %q", calls, tt.calls)
			}
			// The confirm names the repo, pull request and title.
			for _, want := range []string{"Merge o/r #4 \"Title of DEV-1\" (DEV-1)?", tt.out} {
				if !strings.Contains(stdout, want) {
					t.Errorf("stdout %q lacks %q", stdout, want)
				}
			}
		})
	}
}

// runMerge runs afm merge as naresh with stdin (none when empty), wanting
// it to succeed, and returns the API calls it made and what it wrote.
func runMerge(t *testing.T, args []string, stdin string) ([]string, string) {
	t.Helper()
	b := &mergeAPI{}
	a, stdout, stderr := apiApp(t, b)
	a.Getenv = func(k string) string { return map[string]string{"USER": "naresh"}[k] }
	if stdin != "" {
		a.Stdin = strings.NewReader(stdin)
	}
	if code := a.Run(context.Background(), args); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	return b.seen(), stdout.String()
}

func TestMergeOfAPullRequestNotReadySaysWhyAndMergesNothing(t *testing.T) {
	b := &mergeAPI{notReady: map[string]bool{"DEV-1": true}}
	a, _, stderr := apiApp(t, b)
	a.Stdin = strings.NewReader("y\n")
	if code := a.Run(context.Background(), []string{"merge", "--yes", "DEV-1"}); code == exitOK {
		t.Fatal("exit 0 for a pull request that cannot merge")
	}
	// The merge is still asked for, unconfirmed, so the server records it.
	if want := []string{"check latest DEV-1 ", "merge latest DEV-1 unconfirmed"}; !slices.Equal(b.seen(), want) {
		t.Errorf("API calls = %q, want %q", b.seen(), want)
	}
	for _, want := range []string{"behind its base", "base merge: afm merges the base in"} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("stderr %q lacks %q", stderr.String(), want)
		}
	}
}

// An unconfirmed merge the server answers as merged is one an earlier afm
// merge made: afm merge says Merged and succeeds.
func TestMergeOfAPullRequestAnEarlierMergeMergedSaysMerged(t *testing.T) {
	b := &earlierMerged{mergeAPI{notReady: map[string]bool{"DEV-1": true}}}
	a, stdout, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"merge", "--yes", "DEV-1"}); code != exitOK {
		t.Fatalf("exit %d, stderr %q; want Merged", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Merged DEV-1: https://github.com/o/r/pull/4 as abc.") {
		t.Errorf("stdout %q lacks the merge", stdout.String())
	}
}

// earlierMerged answers an unconfirmed merge as merged.
type earlierMerged struct{ mergeAPI }

func (b *earlierMerged) Merge(ctx context.Context, r api.RunRef, key string, o api.MergeOptions) (api.MergeResult, error) {
	o.Unconfirmed = false
	return b.apiBackend.Merge(ctx, r, key, o)
}

// A draft afm marks ready is confirmed and merged: the server marks it
// ready first. One that waits on more than being a draft merges nothing.
func TestMergeOfADraft(t *testing.T) {
	b := &mergeAPI{drafts: map[string]bool{"DEV-1": true, "DEV-2": true}, notReady: map[string]bool{"DEV-2": true}}
	a, stdout, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"merge", "--yes", "DEV-1"}); code != exitOK {
		t.Fatalf("exit %d for a draft afm marks ready, stderr %q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Merged DEV-1") {
		t.Errorf("stdout %q lacks the merge", stdout.String())
	}
	if code := a.Run(context.Background(), []string{"merge", "--yes", "DEV-2"}); code == exitOK {
		t.Fatal("exit 0 for a draft that waits on more")
	}
	if !strings.Contains(stderr.String(), "still a draft; behind its base") {
		t.Errorf("stderr %q lacks the waits", stderr.String())
	}
	if want := []string{"check latest DEV-1 ", "merge latest DEV-1   operator", "check latest DEV-2 ", "merge latest DEV-2 unconfirmed"}; !slices.Equal(b.seen(), want) {
		t.Errorf("API calls = %q, want %q", b.seen(), want)
	}
}

// orderAPI is mergeAPI whose pull request waits only on the merge order:
// it merges after an unmerged blocker. Its merges record the reason for
// going ahead of the order.
type orderAPI struct{ mergeAPI }

func (b *orderAPI) MergeCheck(_ context.Context, r api.RunRef, key, repo string) (api.MergePR, error) {
	p := b.pr(key, 4, 0)
	p.Ready, p.AheadOfOrder = false, true
	p.Waits = []string{"waits on DEV-0, which writes the orders-api contract it uses: it merges after it"}
	return p, b.record("check %s %s %s", r, key, repo)
}

func (b *orderAPI) Merge(ctx context.Context, r api.RunRef, key string, o api.MergeOptions) (api.MergeResult, error) {
	if o.Unconfirmed {
		return b.mergeAPI.Merge(ctx, r, key, o)
	}
	return api.MergeResult{Ticket: key, URL: "u", Commit: "abc"}, b.record("merge %s %s by %s ahead of order: %s", r, key, o.By, o.AheadOfOrder)
}

// afm merge --ahead-of-order merges a pull request whose only wait is an
// unmerged blocker it merges after, saying who and why; without the flag
// the refusal is as before and names the flag.
func TestMergeAheadOfOrder(t *testing.T) {
	b := &orderAPI{}
	a, stdout, stderr := apiApp(t, b)
	a.Getenv = func(k string) string { return map[string]string{"USER": "naresh"}[k] }
	if code := a.Run(context.Background(), []string{"merge", "--yes", "DEV-1"}); code == exitOK {
		t.Fatal("exit 0 for a pull request that merges after an unmerged blocker")
	}
	for _, want := range []string{"waits on DEV-0", "afm merge DEV-1 --ahead-of-order"} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("stderr %q lacks %q", stderr.String(), want)
		}
	}
	args := []string{"merge", "--yes", "--ahead-of-order", "DEV-0 is held until it merges", "DEV-1"}
	if code := a.Run(context.Background(), args); code != exitOK {
		t.Fatalf("exit %d with --ahead-of-order, stderr %q", code, stderr.String())
	}
	// The refused merge is still asked for, unconfirmed, so it is recorded.
	want := []string{"check latest DEV-1 ", "merge latest DEV-1 unconfirmed", "check latest DEV-1 ",
		"merge latest DEV-1 by naresh ahead of order: DEV-0 is held until it merges"}
	if !slices.Equal(b.seen(), want) {
		t.Errorf("API calls = %q, want %q", b.seen(), want)
	}
	if !strings.Contains(stdout.String(), "ahead of its merge order") {
		t.Errorf("stdout %q does not say it merges ahead of its merge order", stdout.String())
	}
}

// --ahead-of-order never merges a pull request that waits on more than
// its merge order.
func TestMergeAheadOfOrderStillNeedsTheRestReady(t *testing.T) {
	b := &mergeAPI{notReady: map[string]bool{"DEV-1": true}}
	a, _, _ := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"merge", "--yes", "--ahead-of-order", "why", "DEV-1"}); code == exitOK {
		t.Fatal("exit 0 for a pull request behind its base")
	}
	if want := []string{"check latest DEV-1 ", "merge latest DEV-1 unconfirmed"}; !slices.Equal(b.seen(), want) {
		t.Errorf("API calls = %q, want %q: the check, then the request recorded unconfirmed", b.seen(), want)
	}
}

func TestMergeEpicReadyConfirmsOnceThenMergesInOrder(t *testing.T) {
	b := &mergeAPI{notReady: map[string]bool{"DEV-2": true}}
	a, stdout, stderr := apiApp(t, b)
	a.Getenv = func(k string) string { return map[string]string{"USER": "naresh"}[k] }
	a.Stdin = strings.NewReader("yes\n")
	if code := a.Run(context.Background(), []string{"merge", "--epic", "ORBIT", "--ready"}); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if want := []string{"list ORBIT", "merge all ORBIT DEV-1,DEV-3 naresh true"}; !slices.Equal(b.seen(), want) {
		t.Fatalf("API calls = %q, want %q", b.seen(), want)
	}
	for _, want := range []string{"1. o/r #4 \"Title of DEV-1\" (DEV-1)", "2. o/r #6 \"Title of DEV-3\" (DEV-3)",
		"Merge these 2 pull requests in this order?", "Merged DEV-1: u-DEV-1 as c-DEV-1", "Merged DEV-3"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("stdout %q lacks %q", stdout.String(), want)
		}
	}
}

func TestMergeEpicReadyWithoutTheConfirmMergesNothing(t *testing.T) {
	b := &mergeAPI{}
	a, stdout, _ := apiApp(t, b)
	a.Stdin = strings.NewReader("\n")
	if code := a.Run(context.Background(), []string{"merge", "--epic", "ORBIT", "--ready"}); code != exitOK {
		t.Fatalf("exit %d", code)
	}
	if !slices.Equal(b.seen(), []string{"list ORBIT"}) || !strings.Contains(stdout.String(), "Not merged.") {
		t.Errorf("calls %q, stdout %q; want nothing merged", b.seen(), stdout.String())
	}
}

func TestMergeEpicReadyStopsAtTheFirstFailure(t *testing.T) {
	b := &mergeAPI{failAt: "DEV-2"}
	a, stdout, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"merge", "--epic", "ORBIT", "--ready", "--yes"}); code == exitOK {
		t.Fatal("exit 0 after a merge failed")
	}
	if !strings.Contains(stdout.String(), "Merged DEV-1") {
		t.Errorf("stdout %q lacks the merge before the failure", stdout.String())
	}
	for _, want := range []string{"stopped at DEV-2: conflict: GitHub refused", "not tried: DEV-3"} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("stderr %q lacks %q", stderr.String(), want)
		}
	}
}

func TestMergeEpicWithNothingReady(t *testing.T) {
	b := &mergeAPI{notReady: map[string]bool{"DEV-1": true, "DEV-2": true, "DEV-3": true}}
	a, stdout, _ := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"merge", "--epic", "ORBIT", "--ready"}); code != exitOK {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(stdout.String(), "Nothing in ORBIT is ready to merge") || !strings.Contains(stdout.String(), "DEV-2: behind its base") {
		t.Errorf("stdout %q, want it to say nothing is ready and why", stdout.String())
	}
}

// afm merge --epic shows who is in each merge line and who stepped out of
// it, with why, whether or not anything is ready.
func TestMergeEpicShowsTheMergeLine(t *testing.T) {
	want := []string{"Merge line in o/r:", "  DEV-1 #4: next in line",
		"  DEV-2 #5: waits on DEV-0, which stepped out of the merge line (held): it builds on DEV-0",
		"  DEV-3 #6: waits its turn to merge (1 ahead)", "Stepped out of the merge line in o/r:", "  DEV-0 #3: held: waits on a person"}
	for _, notReady := range []map[string]bool{nil, {"DEV-1": true, "DEV-2": true, "DEV-3": true}} {
		b := &mergeAPI{inLine: true, notReady: notReady}
		a, stdout, _ := apiApp(t, b)
		a.Stdin = strings.NewReader("\n")
		if code := a.Run(context.Background(), []string{"merge", "--epic", "ORBIT", "--ready"}); code != exitOK {
			t.Fatalf("exit %d", code)
		}
		for _, w := range want {
			if !strings.Contains(stdout.String(), w+"\n") {
				t.Errorf("stdout %q lacks %q", stdout.String(), w)
			}
		}
	}
}

func TestMergeUsage(t *testing.T) {
	for _, args := range [][]string{
		{"merge", "--epic", "ORBIT"},          // --ready is how the whole epic merges
		{"merge", "--epic", "ORBIT", "DEV-1"}, // one or the other
		{"merge", "--ready"},
	} {
		a, _, _ := apiApp(t, &mergeAPI{})
		if code := a.Run(context.Background(), args); code != exitUsage {
			t.Errorf("%q: exit %d, want usage", args, code)
		}
	}
}
