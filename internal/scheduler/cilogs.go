package scheduler

import (
	"context"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// ciLogStore keeps a ticket's failed checks' whole logs for the hub's
// ci_log tool. *store.Store is one.
type ciLogStore interface {
	SetCILogs(ctx context.Context, runID int64, key string, pr int, head string, logs []store.CILog) error
}

// keepCILogs keeps the whole log of each failed job a fix round sends key's
// builder, its own and those that failed beside it, so the builder can read
// more than the prompt quotes. One that cannot be kept is logged: the
// prompt still quotes the failed step.
func (s *Scheduler) keepCILogs(ctx context.Context, key string, pr int, head string, failed []github.FailedCheck) {
	st, ok := s.d.Store.(ciLogStore)
	if !ok {
		return
	}
	var logs []store.CILog
	for _, f := range failed {
		if f.Full != "" {
			logs = append(logs, store.CILog{Check: f.Name, JobID: f.JobID, Log: f.Full})
		}
		for _, j := range f.Related {
			if j.Full != "" {
				logs = append(logs, store.CILog{Check: j.Name, JobID: j.JobID, Log: j.Full})
			}
		}
	}
	if err := st.SetCILogs(ctx, s.cfg.RunID, key, pr, head, logs); err != nil {
		s.log.Warn("keep the failed checks' logs for ci_log", "ticket", key, "pr", pr, "err", err)
	}
}

// keptLogs reports whether any failed job's whole log was read, so ci_log
// has something to read.
func keptLogs(failed []github.FailedCheck) bool {
	for _, f := range failed {
		if f.Full != "" {
			return true
		}
		for _, j := range f.Related {
			if j.Full != "" {
				return true
			}
		}
	}
	return false
}

// ciLogHint tells a builder in a CI fix round how to read more of a log
// than the prompt quotes, which it cannot fetch itself.
const ciLogHint = "\nTo read more of a check's log than is quoted here, such as lines afm cut or a test's own diagnostics, " +
	"call the hub's ci_log tool with the check's name and a line range or a search text. You need no gh access for it.\n"
