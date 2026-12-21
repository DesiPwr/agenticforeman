package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/ship"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// describeShipper is a shipper whose open pull request's description afm
// can rewrite without a push. It keeps each description written and how
// many pushes had been made when it was.
type describeShipper struct {
	*fakeShipper
	dmu      sync.Mutex
	last     string
	bodies   []string
	atPushes []int
}

func (f *describeShipper) Describe(_ context.Context, t ship.Ticket, _ int, sections []ship.Section) (bool, error) {
	body := tracker.Criteria(t.Description)
	for _, s := range sections {
		body += "\n## " + s.Heading + "\n" + s.Markdown
	}
	f.mu.Lock()
	pushes := f.publishes[t.Key]
	f.mu.Unlock()
	f.dmu.Lock()
	defer f.dmu.Unlock()
	if body == f.last {
		return false, nil
	}
	f.last = body
	f.bodies = append(f.bodies, body)
	f.atPushes = append(f.atPushes, pushes)
	return true, nil
}

func (f *describeShipper) described() ([]string, []int) {
	f.dmu.Lock()
	defer f.dmu.Unlock()
	return slices.Clone(f.bodies), slices.Clone(f.atPushes)
}

// staleReview is the required Claude review, job 9, failed on head h1 an
// hour ago, before anything afm wrote into the description since.
func staleReview() github.CIStatus {
	return github.CIStatus{HeadSHA: "h1", Reported: 1, Changed: []string{"internal/a.go"},
		Failed: []github.FailedCheck{{Name: "Claude review", JobID: 9, Log: "verdict: needs-work", Completed: time.Now().Add(-time.Hour)}}}
}

func staleRig(t *testing.T) (*rig, *fakeCI, *describeShipper, *Scheduler) {
	t.Helper()
	r, ci, s := ciRig(t, staleReview(), pendingOn("h1"), passedOn("h1"))
	ci.gated = 1 // the review reads failed until afm asks for a rerun
	s.cfg.ReviewChecks = []string{"Claude review"}
	ci.comments = map[string]string{"Claude review": "## Needs work\n\nAdd a Follow-up tickets section"}
	sh := &describeShipper{fakeShipper: r.shipper}
	s.d.Shipper = sh
	return r, ci, sh, s
}

func (r *rig) rerunEvents(t *testing.T) []ciBody {
	t.Helper()
	var out []ciBody
	for _, e := range r.ciEvents(t) {
		if e.Kind != EventCIRerun {
			continue
		}
		var b ciBody
		if err := json.Unmarshal([]byte(e.Body), &b); err != nil {
			t.Fatal(err)
		}
		out = append(out, b)
	}
	return out
}

// The builder answers a failed review by writing the section
// it asks for. afm writes it into the description before any push, and the
// review that failed on the old description is run again rather than
// spent as a second fix round.
func TestSectionsWrittenUpdateTheDescriptionAndRerunTheStaleReview(t *testing.T) {
	t.Parallel()
	r, ci, sh, s := staleRig(t)
	r.builder.onResume = func(string) {
		sec := store.PRSection{RunID: r.runID, TicketKey: "DEV-1", Heading: "Follow-up tickets", Markdown: "* DEV-9"}
		if err := r.store.SetPRSection(context.Background(), sec); err != nil {
			t.Error(err)
		}
	}
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the rerun", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	bodies, pushes := sh.described()
	if len(bodies) == 0 || !strings.Contains(bodies[0], "Follow-up tickets") || pushes[0] != 1 {
		t.Errorf("descriptions %q written after pushes %v, want the section written before the fix round's push", bodies, pushes)
	}
	if got := r.resumes(); len(got) != 1 {
		t.Errorf("resumes = %d, want one fix round and no second for the stale review", len(got))
	}
	if got := ci.rerunFailed(); !slices.Equal(slices.Concat(got...), []int64{9}) {
		t.Errorf("reran %v, want the review's workflow run once, by job 9", got)
	}
	reruns := r.rerunEvents(t)
	if len(reruns) != 1 || reruns[0].Rule != RuleDescription || !slices.Equal(reruns[0].Checks, []string{"Claude review"}) ||
		!strings.Contains(reruns[0].Why["Claude review"], "Follow-up tickets") {
		t.Errorf("rerun events = %+v, want one naming the review and the section written", reruns)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A rerun GitHub refuses is asked again next poll; the stale review is
// never sent to the builder meanwhile.
func TestARefusedRerunOfAStaleReviewIsTriedAgainNotSentToTheBuilder(t *testing.T) {
	t.Parallel()
	r, ci, _, s := staleRig(t)
	ci.failedRerunErrs = []error{errors.New("HTTP 502")}
	r.tracker.reword("Do it.\n\n" + oldCriteria)
	r.shipper.onPublish = func(string) { r.tracker.reword("Do it.\n\n" + newCriteria) }
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the rerun", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	if got := r.resumes(); len(got) != 0 {
		t.Errorf("resumes = %d, want no fix round while the rerun is refused", len(got))
	}
	if got := ci.rerunFailed(); !slices.Equal(slices.Concat(got...), []int64{9}) {
		t.Errorf("reran %v, want the review's workflow run once it was accepted", got)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// The operator's decision changes the criteria while the
// pull request waits on a failed review. afm reads them, rewrites the
// description without a push and runs the review again, with no fix round.
func TestChangedCriteriaUpdateTheDescriptionAndRerunTheStaleReview(t *testing.T) {
	t.Parallel()
	r, ci, sh, s := staleRig(t)
	r.tracker.reword("Do it.\n\n" + oldCriteria)
	r.shipper.onPublish = func(string) { r.tracker.reword("Do it.\n\n" + newCriteria) }
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the rerun", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	bodies, pushes := sh.described()
	if len(bodies) != 1 || bodies[0] != "* The API returns the totals" || pushes[0] != 1 {
		t.Errorf("descriptions %q written after pushes %v, want the new criteria written once, with no push", bodies, pushes)
	}
	if got := r.resumes(); len(got) != 0 {
		t.Errorf("resumes = %d, want no fix round for a stale review", len(got))
	}
	if got := ci.rerunFailed(); !slices.Equal(slices.Concat(got...), []int64{9}) {
		t.Errorf("reran %v, want the review's workflow run once, by job 9", got)
	}
	reruns := r.rerunEvents(t)
	if len(reruns) != 1 || reruns[0].Rule != RuleDescription || !strings.Contains(reruns[0].Why["Claude review"], "criteria changed") {
		t.Errorf("rerun events = %+v, want one saying the criteria changed", reruns)
	}
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, "DEV-1", EventPRDescribed)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || !strings.Contains(evs[0].Body, "criteria changed") {
		t.Errorf("description events = %+v, want one saying why", evs)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}
