package github

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// checkRunJSON is one Actions check run on the fake head, in its own suite.
func checkRunJSON(id int64, name, status, conclusion, started string) string {
	return fmt.Sprintf(`{"id":%d,"name":%q,"status":%q,"conclusion":%q,"started_at":%q,"app":{"slug":"github-actions"},"check_suite":{"id":%d}}`,
		id, name, status, conclusion, started, id)
}

// A check that runs more than once on a head is judged by its newest run
// alone: an older failed or superseded
// cancelled run is not a failure, and a lone cancelled run is a failure
// marked cancelled, so afm reruns it rather than send it to the builder.
func TestCIStatusJudgesEachCheckByItsNewestRun(t *testing.T) {
	t.Parallel()
	const (
		early = "2026-12-05T23:50:00Z"
		late  = "2026-12-06T00:24:00Z"
	)
	tests := []struct {
		name          string
		runs          []string
		wantFailed    []string
		wantCancelled bool
		wantPending   int
	}{
		{"failed then passed", []string{
			checkRunJSON(1, "PR Conventions", "completed", "failure", early),
			checkRunJSON(2, "PR Conventions", "completed", "success", late),
		}, nil, false, 0},
		{"passed listed before an older failure", []string{
			checkRunJSON(2, "PR Conventions", "completed", "success", late),
			checkRunJSON(1, "PR Conventions", "completed", "failure", early),
		}, nil, false, 0},
		{"cancelled then passed", []string{
			checkRunJSON(47612452746, "PR Conventions", "completed", "cancelled", early),
			checkRunJSON(47612457374, "PR Conventions", "completed", "success", late),
		}, nil, false, 0},
		{"passed then failed", []string{
			checkRunJSON(3, "PR Conventions", "completed", "success", early),
			checkRunJSON(1, "PR Conventions", "completed", "failure", late),
		}, []string{"PR Conventions"}, false, 0},
		{"failed then still running", []string{
			checkRunJSON(1, "PR Conventions", "completed", "failure", early),
			checkRunJSON(2, "PR Conventions", "in_progress", "", late),
		}, nil, false, 1},
		{"a lone cancelled run", []string{
			checkRunJSON(1, "PR Conventions", "completed", "cancelled", early),
		}, []string{"PR Conventions"}, true, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, dir := fakeClient(t)
			setCI(t, dir, `[]`, `{"check_runs":[`+strings.Join(tt.runs, ",")+`]}`, noStatuses)
			put(t, dir, filesFile, ok(`[]`))
			put(t, dir, "api-GET-repos_o_r_actions_jobs_1_logs.http", ok("log\n"))
			st, err := c.CIStatus(context.Background(), 5, nil)
			if err != nil {
				t.Fatalf("CIStatus: %v", err)
			}
			checkOneCheck(t, st, tt.wantFailed, tt.wantCancelled, tt.wantPending)
		})
	}
}

// checkOneCheck says where st differs from one check reported once, with
// the failures, cancellation and pending count wanted.
func checkOneCheck(t *testing.T, st CIStatus, wantFailed []string, wantCancelled bool, wantPending int) {
	t.Helper()
	if st.Reported != 1 || len(st.Checks) != 1 {
		t.Errorf("Reported = %d, Checks = %+v, want the one check once", st.Reported, st.Checks)
	}
	var failed []string
	for _, f := range st.Failed {
		failed = append(failed, f.Name)
	}
	if strings.Join(failed, ",") != strings.Join(wantFailed, ",") {
		t.Errorf("Failed = %v, want %v", failed, wantFailed)
	}
	if len(st.Failed) == 1 && st.Failed[0].Cancelled != wantCancelled {
		t.Errorf("Cancelled = %v, want %v", st.Failed[0].Cancelled, wantCancelled)
	}
	if len(st.Pending) != wantPending {
		t.Errorf("Pending = %v, want %d", st.Pending, wantPending)
	}
}

// afm merge reads Checks, which judges each check by its newest run too.
func TestChecksJudgesEachCheckByItsNewestRun(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	setCI(t, dir, `[]`, `{"check_runs":[`+strings.Join([]string{
		checkRunJSON(1, "PR Conventions", "completed", "cancelled", "2026-12-06T05:30:00Z"),
		checkRunJSON(2, "PR Conventions", "completed", "success", "2026-12-06T05:31:00Z"),
		checkRunJSON(3, "build", "completed", "success", "2026-12-06T05:30:00Z"),
	}, ",")+`]}`, noStatuses)
	ch, err := c.Checks(context.Background(), "h1")
	if err != nil {
		t.Fatal(err)
	}
	if !ch.Passed() || ch.Total != 2 {
		t.Errorf("Checks = %+v, want 2 checks, passed", ch)
	}
}
