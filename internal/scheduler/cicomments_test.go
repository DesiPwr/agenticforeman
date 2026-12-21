package scheduler

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
)

// postingCI is a fakeCI that also answers what each check's author wrote
// on the pull request since its head, as *github.Client's CheckComments.
type postingCI struct {
	*fakeCI
	posts map[string][]string // by check name
	err   error
}

func (p *postingCI) CheckComments(_ context.Context, _ int, check github.FailedCheck) ([]string, error) {
	if p.err != nil {
		return nil, p.err
	}
	return p.posts[check.Name], nil
}

const blockingFinding = `## Claude review

<!--REVIEW-FINDINGS {"status":"BLOCKING","must_fix":["handler.go: the 404 path returns 500"]}-->`

// A review check failed with a blocking
// finding in a comment afm's in-run lookup did not find. The builder could
// not read the pull request and reported blocked. afm reads what the
// check's author wrote since the head with its own access and puts its
// text in the fix round's prompt, beside the log.
func TestAFixRoundGivesTheBuilderWhatTheChecksAuthorWroteOnThePullRequest(t *testing.T) {
	t.Parallel()
	failed := github.CIStatus{HeadSHA: "h1", Reported: 1,
		Failed: []github.FailedCheck{{Name: "Claude review", JobID: 9, App: "github-actions", Log: "Error: Process completed with exit code 1."}}}
	r, fake, s := ciRig(t, failed)
	s.cfg.ReviewChecks = []string{"ai-review / Claude review"}
	ci := &postingCI{fakeCI: fake, posts: map[string][]string{"Claude review": {"Comment by claude[bot]:\n\n" + blockingFinding}}}
	s.d.CI = ci
	r.builder.onResume = func(string) {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		fake.statuses = []github.CIStatus{passedOn("h2")}
	}
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the fix", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	prompts := r.resumes()
	if len(prompts) != 1 {
		t.Fatalf("resumes = %q, want one fix round", prompts)
	}
	for _, want := range []string{"the 404 path returns 500", "BLOCKING", "exit code 1", "need not read the pull request"} {
		if !strings.Contains(prompts[0], want) {
			t.Errorf("fix prompt = %q, want it to hold %q", prompts[0], want)
		}
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestCheckPosts(t *testing.T) {
	t.Parallel()
	failed := []github.FailedCheck{{Name: "Claude review", JobID: 9}, {Name: "test", JobID: 7}}
	tests := []struct {
		name string
		ci   CI
		want map[string]string // a substring of each check's entry; absent wants none
	}{
		{name: "a PR with no comment by the check's author gives the log as today",
			ci: &postingCI{fakeCI: &fakeCI{}}, want: map[string]string{}},
		{name: "each check's posts, joined",
			ci:   &postingCI{fakeCI: &fakeCI{}, posts: map[string][]string{"Claude review": {"first", "second"}}},
			want: map[string]string{"Claude review": "first\n\n---\n\nsecond"}},
		{name: "a client that cannot read them falls back", ci: &fakeCI{}, want: map[string]string{}},
		{name: "a read that fails falls back", ci: &postingCI{fakeCI: &fakeCI{}, err: errors.New("HTTP 502")}, want: map[string]string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t, "DEV-1")
			s := r.scheduler(t, 1)
			s.d.CI = tt.ci
			got := s.checkPosts(context.Background(), "DEV-1", 5, failed)
			if len(got) != len(tt.want) {
				t.Fatalf("checkPosts = %q, want %d entries", got, len(tt.want))
			}
			for name, w := range tt.want {
				if !strings.Contains(got[name], w) {
					t.Errorf("checkPosts[%s] = %q, want it to hold %q", name, got[name], w)
				}
			}
		})
	}
}
