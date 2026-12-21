package scheduler

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
)

// cancelledOn is a head whose one check's newest run was cancelled.
func cancelledOn(head string, job int64, log string, changed ...string) github.CIStatus {
	st := failedOn(head, job, log, changed...)
	st.Failed[0].Cancelled = true
	return st
}

// A lone cancelled run did not finish, so it says nothing about the code:
// it is rerun once, even when its log names a changed file, and never sent
// to the builder.
func TestALoneCancelledRunIsRerunNotSentToTheBuilder(t *testing.T) {
	t.Parallel()
	r, ci, s := ciRig(t, cancelledOn("h1", 7, "internal/a.go: the operation was canceled", "internal/a.go"), pendingOn("h1"), passedOn("h1"))
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the rerun", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	if got := ci.rerunJobs(); !slices.Equal(got, []int64{7}) {
		t.Errorf("reran %v, want job 7 once", got)
	}
	if got := r.resumes(); len(got) != 0 {
		t.Errorf("resumes = %q, want no fix round for a cancelled run", got)
	}
	if got, want := r.ciKinds(t), []string{EventCIRerun, EventCIPending, EventCIPassed}; !slices.Equal(got, want) {
		t.Errorf("CI events = %q, want %q", got, want)
	}
	acts := CIActions(r.ciEvents(t))
	if len(acts) != 1 || acts[0].Action != CIActionRerun || !strings.Contains(acts[0].Checks[0].Why, "cancelled") {
		t.Errorf("CI actions = %+v, want one rerun saying the run was cancelled", acts)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A cancelled run beside a real failure is rerun first; the builder hears
// of the real failure once the rerun finished, and not of the cancelled one.
func TestACancelledRunBesideARealFailureIsRerunBeforeTheFixRound(t *testing.T) {
	t.Parallel()
	broken := github.FailedCheck{Name: "test", JobID: 8, Log: "internal/a.go:12: want 1, got 2"}
	cancelled := github.FailedCheck{Name: "PR Conventions", JobID: 9, Log: "The operation was canceled.", Cancelled: true}
	first := github.CIStatus{HeadSHA: "h1", Reported: 2, Changed: []string{"internal/a.go"}, Failed: []github.FailedCheck{broken, cancelled}}
	after := github.CIStatus{HeadSHA: "h1", Reported: 2, Changed: []string{"internal/a.go"}, Failed: []github.FailedCheck{broken}}
	r, ci, s := ciRig(t, first, after, passedOn("h2"))
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the fix", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	if got := ci.rerunJobs(); !slices.Equal(got, []int64{9}) {
		t.Errorf("reran %v, want the cancelled job 9 once", got)
	}
	prompts := r.resumes()
	if len(prompts) != 1 || strings.Contains(prompts[0], "PR Conventions") {
		t.Errorf("resumes = %q, want one fix round that does not name the cancelled check", prompts)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}
