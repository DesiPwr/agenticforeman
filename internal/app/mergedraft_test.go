package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/merge"
)

// draftPRFixture is mergeFixture with DEV-28's pull request #8 a draft that
// GitHub calls clean.
func draftPRFixture(t *testing.T) *backendFixture {
	t.Helper()
	f := mergeFixture(t)
	f.prs.set(func(p *fakePRs) {
		pr := p.pulls[8]
		pr.Draft = true
		p.pulls[8] = pr
	})
	return f
}

// A draft afm may not mark ready is refused with the wait: GitHub is not
// asked to merge it, and it stays a draft.
func TestMergeRefusesADraftWithTheWait(t *testing.T) {
	t.Parallel()
	f := draftPRFixture(t)
	ctx := context.Background()
	f.prs.set(func(p *fakePRs) { p.checks = map[string]github.Checks{"h8": {Total: 2, Pending: 1}} })

	pr, err := f.b.MergeCheck(ctx, api.Latest, "DEV-28", "")
	if err != nil || pr.Ready || pr.MarksReady || !slices.Contains(pr.Waits, merge.DraftWait) {
		t.Fatalf("MergeCheck = %+v, %v; want not ready, waiting as a draft", pr, err)
	}
	_, err = f.b.Merge(ctx, api.Latest, "DEV-28", api.MergeOptions{Method: "squash"})
	if !errors.Is(err, api.ErrConflict) || !strings.Contains(err.Error(), merge.DraftWait) {
		t.Fatalf("Merge = %v, want a conflict saying it is still a draft", err)
	}
	_, err = f.b.MergeEpicPR(ctx, fixtureEpic, "DEV-28", api.EpicMergeRequest{Confirm: true})
	if !errors.Is(err, api.ErrConflict) || !strings.Contains(err.Error(), merge.DraftWait) {
		t.Fatalf("MergeEpicPR = %v, want a conflict saying it is still a draft", err)
	}
	if readied, _ := f.prs.marks(); len(f.prs.merges) != 0 || len(readied) != 0 {
		t.Fatalf("merged %v, marked ready %v; want neither", f.prs.merges, readied)
	}
}

// A draft green on its head with afm's review clean is one afm would mark
// ready: asked to merge it, afm marks it ready first, then re-checks and
// merges it in the same call.
func TestMergeMarksAReadyableDraftReadyThenMergesIt(t *testing.T) {
	t.Parallel()
	ways := map[string]func(ctx context.Context, f *backendFixture) (api.MergeResult, error){
		"afm merge": func(ctx context.Context, f *backendFixture) (api.MergeResult, error) {
			return f.b.Merge(ctx, api.Latest, "DEV-28", api.MergeOptions{Method: "squash"})
		},
		"Ready to merge": func(ctx context.Context, f *backendFixture) (api.MergeResult, error) {
			return f.b.MergeEpicPR(ctx, fixtureEpic, "DEV-28", api.EpicMergeRequest{Confirm: true})
		},
	}
	for how, mergeIt := range ways {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			f := draftPRFixture(t)
			ctx := context.Background()
			pr, err := f.b.MergeCheck(ctx, api.Latest, "DEV-28", "")
			if err != nil || pr.Ready || !pr.MarksReady || !slices.Equal(pr.Waits, []string{merge.DraftWait}) {
				t.Fatalf("MergeCheck = %+v, %v; want a draft afm marks ready", pr, err)
			}
			if res, err := mergeIt(ctx, f); err != nil || res.PR != 8 {
				t.Fatalf("merge = %+v, %v; want #8 merged", res, err)
			}
			wantReadiedThenMerged(t, f)
		})
	}
}

// wantReadiedThenMerged wants f's #8 marked ready, then merged.
func wantReadiedThenMerged(t *testing.T, f *backendFixture) {
	t.Helper()
	if readied, _ := f.prs.marks(); !slices.Equal(readied, []int{8}) || !slices.Equal(f.prs.merges, []int{8}) {
		t.Fatalf("marked ready %v, merged %v; want #8 both", readied, f.prs.merges)
	}
	evs, err := f.st.ListSubjectEvents(context.Background(), f.run.ID, "DEV-28", EventMarkedReady, EventOperatorMerged)
	if err != nil || len(evs) != 2 || evs[0].Kind != EventMarkedReady || evs[1].Kind != EventOperatorMerged {
		t.Fatalf("events = %+v, %v; want marked ready, then merged", evs, err)
	}
}
