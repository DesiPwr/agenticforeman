package scheduler

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/hub"
)

// retitleShipper is a shipper whose pull request has a title afm can
// correct to want.
type retitleShipper struct {
	*fakeShipper
	tmu      sync.Mutex
	title    string
	want     string
	retitles []string // the titles set
}

func (f *retitleShipper) PRTitle(context.Context, int) (string, error) {
	f.tmu.Lock()
	defer f.tmu.Unlock()
	return f.title, nil
}

func (f *retitleShipper) Retitle(_ context.Context, _, _ string, _ int, _ []string) (string, error) {
	f.tmu.Lock()
	defer f.tmu.Unlock()
	if f.title == f.want {
		return "", nil
	}
	f.title = f.want
	f.retitles = append(f.retitles, f.want)
	return f.want, nil
}

func (f *retitleShipper) set() []string {
	f.tmu.Lock()
	defer f.tmu.Unlock()
	return slices.Clone(f.retitles)
}

// conventionsFailed is the PR Conventions check, job 9, failing on head h1,
// its log naming log.
func conventionsFailed(log string) github.CIStatus {
	return github.CIStatus{HeadSHA: "h1", Reported: 1, Changed: []string{"orbit/clock_test.go"},
		Failed: []github.FailedCheck{{Name: "PR Conventions", JobID: 9, Log: log}}}
}

func namingRig(t *testing.T, title, want string, statuses ...github.CIStatus) (*rig, *fakeCI, *retitleShipper, *Scheduler) {
	t.Helper()
	r, ci, s := ciRig(t, statuses...)
	sh := &retitleShipper{fakeShipper: r.shipper, title: title, want: want}
	s.d.Shipper = sh
	return r, ci, sh, s
}

func TestAPRTitleCheckFailureIsCorrectedByAfmAndCIRunsAgain(t *testing.T) {
	t.Parallel()
	bad, good := "feat: DEV-1 Title DEV-1", "test(orbit): DEV-1 Title DEV-1"
	log := `PR title "` + bad + `" must be shaped type(scope): KEY summary` + "\nError: Process completed with exit code 1."
	r, ci, sh, s := namingRig(t, bad, good, conventionsFailed(log), pendingOn("h1"), passedOn("h1"))
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the retitle", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	if got := sh.set(); !slices.Equal(got, []string{good}) {
		t.Errorf("retitled to %q, want %q once", got, good)
	}
	if got := ci.rerunJobs(); !slices.Equal(got, []int64{9}) {
		t.Errorf("reran %v, want the title check's job 9", got)
	}
	if got := r.resumes(); len(got) != 0 {
		t.Errorf("resumes = %q, want the builder never sent a title failure", got)
	}
	if got, want := r.ciKinds(t), []string{EventCIRetitle, EventCIPending, EventCIPassed}; !slices.Equal(got, want) {
		t.Errorf("CI events = %q, want %q", got, want)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestATitleCheckStillFailingOnATitleInShapeGoesToTheInbox(t *testing.T) {
	t.Parallel()
	good := "test(orbit): DEV-1 Title DEV-1"
	log := `PR title "` + good + `" must be shaped KEY: summary`
	r, ci, sh, s := namingRig(t, good, good, conventionsFailed(log))
	done := runAsync(context.Background(), s)
	waitFor(t, "the person told", func() bool { return len(r.messagesTo(t, hub.Operator)) > 0 })

	inbox := r.messagesTo(t, hub.Operator)
	if len(inbox) != 1 || !strings.Contains(inbox[0].Body, "PR Conventions") || !strings.Contains(inbox[0].Body, good) {
		t.Errorf("inbox = %+v, want one message naming the check and the title", inbox)
	}
	if got := sh.set(); len(got) != 0 {
		t.Errorf("retitled to %q, want no edit of a title already in shape", got)
	}
	if got := ci.rerunJobs(); len(got) != 0 {
		t.Errorf("reran %v, want none", got)
	}
	if got := r.resumes(); len(got) != 0 {
		t.Errorf("resumes = %q, want the builder never sent a title failure", got)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestABranchNameCheckFailureGoesToTheInboxNotTheBuilder(t *testing.T) {
	t.Parallel()
	branch := "afm/dev-1-title-dev-1"
	log := "branch " + branch + " must be shaped type/KEY-slug"
	r, ci, sh, s := namingRig(t, "x (DEV-1)", "x (DEV-1)", conventionsFailed(log))
	done := runAsync(context.Background(), s)
	waitFor(t, "the person told", func() bool { return len(r.messagesTo(t, hub.Operator)) > 0 })

	inbox := r.messagesTo(t, hub.Operator)
	if len(inbox) != 1 || !strings.Contains(inbox[0].Body, branch) || !strings.Contains(inbox[0].Body, "PR Conventions") {
		t.Errorf("inbox = %+v, want one message naming the check and the branch", inbox)
	}
	if len(sh.set()) != 0 || len(ci.rerunJobs()) != 0 || len(r.resumes()) != 0 {
		t.Errorf("retitles %q, reruns %v, resumes %q: want none for a branch name", sh.set(), ci.rerunJobs(), r.resumes())
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestAFailureNamingAChangedFileIsRealEvenIfItNamesTheTitle(t *testing.T) {
	t.Parallel()
	bad := "feat: DEV-1 Title DEV-1"
	log := bad + "\n--- FAIL: TestClock\n    clock_test.go:12: want 1"
	r, _, sh, s := namingRig(t, bad, "test(orbit): DEV-1 Title DEV-1", conventionsFailed(log), passedOn("h2"))
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the fix", func() bool { st, _ := r.ciState(t); return st == CIPassed })
	if len(sh.set()) != 0 || len(r.resumes()) != 1 {
		t.Errorf("retitles %q, resumes %d: want a fix round, not a retitle", sh.set(), len(r.resumes()))
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}
