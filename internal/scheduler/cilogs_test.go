package scheduler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
)

// SonarQube's job failed because its scan never
// reached SonarQube. Its log, colour codes taken out as afm reads it, is
// an infrastructure failure: rerun, never sent to a fix round, and not
// rerun under the flaky rule.
func TestASonarScanFailureIsRerunAsInfrastructure(t *testing.T) {
	t.Parallel()
	sonar := "bash scripts/sonar.sh\nERROR Analysis never reached SonarQube (scanner exited 1). " +
		"This is a scan failure, not a quality gate failure.\n##[error]Process completed with exit code 1."
	r, ci, s := ciRig(t, failedOn("h1", 7, sonar, "internal/a.go"), pendingOn("h1"), passedOn("h1"))
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the rerun", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	if got := ci.rerunJobs(); !slices.Equal(got, []int64{7}) {
		t.Errorf("reran %v, want job 7 once", got)
	}
	if got := r.resumes(); len(got) != 0 {
		t.Errorf("resumes = %q, want no fix round for a scan that never ran", got)
	}
	acts := CIActions(r.ciEvents(t))
	if len(acts) != 1 || acts[0].Rule != RuleInfra || !strings.Contains(acts[0].Checks[0].Why, "not a quality gate failure") {
		t.Errorf("CI actions = %+v, want one rerun under the infrastructure rule naming the scan failure", acts)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A log afm could not read is named so in the fix round's event
// and prompt, with gh's reason, so the builder is told rather than finding
// out.
func TestAFixRoundSaysWhichLogCouldNotBeRead(t *testing.T) {
	t.Parallel()
	why := "gh api repos/o/r/actions/jobs/7/logs: exit status 1: the response contains terminal escape sequences"
	unread := github.UnreadLog(errors.New(why))
	r, _, s := ciRig(t,
		failedOn("h1", 7, unread, "internal/a.go"),
		pendingOn("h1"),
		failedOn("h1", 8, unread, "internal/a.go"),
		passedOn("h2"))
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	acts := CIActions(r.ciEvents(t))
	if len(acts) != 2 || acts[1].Action != CIActionFixRound {
		t.Fatalf("CI actions = %+v, want a rerun then a fix round", acts)
	}
	if logs := acts[1].Logs; len(logs) != 1 || logs[0].Unread != why {
		t.Errorf("fix round logs = %+v, want job 8's log marked unread with gh's reason", logs)
	}
	prompts := r.resumes()
	if len(prompts) != 1 || !strings.Contains(prompts[0], "afm could not read this check's log") || !strings.Contains(prompts[0], why) {
		t.Errorf("fix prompt = %q, want it saying the log could not be read, and why", prompts)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}
