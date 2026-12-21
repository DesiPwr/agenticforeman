package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/review"
)

// criterionPrefix starts the name of a failure ciStepFailures makes, so
// it reads as a criterion rather than a CI check.
const criterionPrefix = "criterion: "

// whyCriterion is why a criterion checked at the CI step got a fix round.
const whyCriterion = "a criterion QA left for the CI step does not hold on the CI results"

// ciStep reads the criteria the ticket's last QA round left for the CI
// step, once a head. QA records them before the pull request opens, so the
// record outlives a restart.
func (s *Scheduler) ciStep(ctx context.Context, l *loop, key string) ([]review.CIStep, error) {
	w := l.waiting[key]
	if w.ci.stepRead {
		return w.ci.steps, nil
	}
	evs, err := s.d.Store.ListSubjectEvents(ctx, s.cfg.RunID, key, review.EventQAFindings)
	if err != nil {
		return nil, fmt.Errorf("read QA's criteria for the CI step: %w", err)
	}
	var steps []review.CIStep
	if len(evs) > 0 {
		var r review.Recorded
		if err := json.Unmarshal([]byte(evs[len(evs)-1].Body), &r); err != nil {
			return nil, fmt.Errorf("read QA's criteria for the CI step: %w", err)
		}
		steps = r.CIStep
	}
	w.ci.steps, w.ci.stepRead = steps, true
	l.waiting[key] = w
	return steps, nil
}

// ciStepFailures checks each criterion left for the CI step against a head
// whose counted checks all passed, and returns one failure for each that
// does not hold, its log saying why. A criterion naming no check holds once
// every counted check passed. A criterion naming a check that runs only
// locally is met by afm's recorded run of it on the head, never by GitHub,
// where no workflow runs it on a pull request.
func ciStepFailures(steps []review.CIStep, st github.CIStatus, local localChecks) []github.FailedCheck {
	var out []github.FailedCheck
	for _, step := range steps {
		why := ""
		if step.Check != "" && !reported(step.Check, st) && local.isLocal(step.Check) {
			why = localBroken(step, st.HeadSHA, local.runs)
		} else {
			why = ciStepBroken(step, st)
		}
		if why != "" {
			out = append(out, github.FailedCheck{Name: criterionPrefix + step.Criterion,
				Log: fmt.Sprintf("A criterion QA left for the CI step does not hold: %s\nOn head %s, %s.", step.Criterion, st.HeadSHA, why)})
		}
	}
	return out
}

// ciStepBroken says why step does not hold on st, or is empty when it does.
// Every check of its name must pass, and in time when it has one.
func ciStepBroken(step review.CIStep, st github.CIStatus) string {
	if step.Check == "" {
		return ""
	}
	allowed := time.Duration(step.MaxSeconds) * time.Second
	found := false
	for _, c := range st.Checks {
		if !github.CheckListed(c.Name, []string{step.Check}) {
			continue
		}
		found = true
		switch {
		case c.Result != github.ResultPassed:
			return fmt.Sprintf("CI check %s %s", c.Name, c.Result)
		case allowed == 0:
		case c.Started.IsZero() || c.Completed.IsZero():
			return fmt.Sprintf("CI check %s reported no timing, so its time cannot be checked against %s", c.Name, allowed)
		case c.Completed.Sub(c.Started) > allowed:
			return fmt.Sprintf("CI check %s took %s; the criterion allows %s", c.Name, c.Completed.Sub(c.Started), allowed)
		}
	}
	if !found {
		return fmt.Sprintf("no CI check named %s reported", step.Check)
	}
	return ""
}

// reported reports whether GitHub reported check on the head. Such a check
// runs where afm can read it, so its result there counts whatever the
// workflows or local_only say: classing it local only would ask the
// builder for a run it may have no way to make.
func reported(check string, st github.CIStatus) bool {
	for _, c := range st.Checks {
		if github.CheckListed(c.Name, []string{check}) {
			return true
		}
	}
	return false
}

// isCriterion reports whether a failure is a criterion checked at the CI
// step rather than a CI check.
func isCriterion(f github.FailedCheck) bool {
	return f.JobID == 0 && strings.HasPrefix(f.Name, criterionPrefix)
}
