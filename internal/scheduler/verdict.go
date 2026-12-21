package scheduler

import (
	"context"
	"regexp"

	"github.com/DesiPwr/agenticforeman/internal/github"
)

// A review bot's verdict names a blocking finding when its status says
// BLOCKING (a REVIEW-FINDINGS block's, in JSON or YAML) or its must_fix
// list is not empty.
var (
	statusBlocking = regexp.MustCompile(`(?i)\bstatus\b["']?\s*[:=]\s*["']?blocking\b`)
	mustFix        = regexp.MustCompile(`(?i)\bmust_fix\b["']?\s*[:=]\s*(?:\[\s*[^\s\]]|\{|\r?\n\s*-\s|[1-9])`)
)

// blockingVerdict reports whether a comment carries a review verdict that
// names a blocking finding.
func blockingVerdict(comment string) bool {
	return statusBlocking.MatchString(comment) || mustFix.MatchString(comment)
}

// readVerdicts reads, once for each failed Actions job on the head, the
// comment its workflow wrote on the pull request, and keeps those whose
// verdict is blocking: such a check failed on its findings, not its
// infrastructure, whatever its log says. Review checks afm was
// told of are judged as reviews already. A comment that cannot be read
// counts as no verdict.
func (s *Scheduler) readVerdicts(ctx context.Context, l *loop, key string, st github.CIStatus) {
	ci, w := s.lane(key).CI, l.waiting[key]
	if ci == nil {
		return
	}
	if w.ci.verdictRead == nil {
		w.ci.verdictRead, w.ci.verdicts = map[int64]bool{}, map[string]string{}
	}
	for _, f := range st.Failed {
		if f.JobID == 0 || w.ci.verdictRead[f.JobID] || isCriterion(f) || isReview(f.Name, s.cfg.ReviewChecks) {
			continue
		}
		w.ci.verdictRead[f.JobID] = true
		c, err := ci.ReviewComment(ctx, w.pr, f)
		if err != nil || !blockingVerdict(c) {
			continue
		}
		w.ci.verdicts[f.Name] = c
	}
	l.waiting[key] = w
}

// withoutVerdicts is st with the failed checks whose verdict is blocking
// taken out, for the infrastructure test: their findings are real.
func withoutVerdicts(ci ciState, st github.CIStatus) github.CIStatus {
	var rest []github.FailedCheck
	for _, f := range st.Failed {
		if _, ok := ci.verdicts[f.Name]; !ok {
			rest = append(rest, f)
		}
	}
	st.Failed = rest
	return st
}
