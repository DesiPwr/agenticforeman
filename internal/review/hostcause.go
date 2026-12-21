package review

import (
	"errors"
	"os/exec"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/sandbox"
)

// Host-side causes: a check failed because of the machine it ran on, not
// the ticket's code. Such a failure is never the builder's to fix: the gate
// runs the check again, and a stall of nothing else is retried by afm
// without using the ticket's one retry. Of 152 failed in-stack
// checks on one repo in a week, about 100 were these.
const (
	HostTimedOut = "the check ran past its time limit"
	HostKilled   = "the check was killed by a signal"
	HostExit137  = "the check was killed with exit 137 (out of memory, or stopped by the host)"
	HostSetup    = "the stack failed to set up before any test ran"
)

// maxHostReruns is how many times one round's checks are run again while
// every failure is host-side, before the gate stalls on them.
const maxHostReruns = 2

// timedOutLine starts the output of a check afm stopped at its limit, in
// the gate and in a stack alike.
const timedOutLine = "timed out after "

// plainHostCause is the host-side cause of a check run on the host that
// ended with err, when there is one. A signal while ctx still runs is the
// host's: a stopping run's own cancel is not.
func plainHostCause(ctxErr, err error) string {
	var exit *exec.ExitError
	if err == nil || !errors.As(err, &exit) {
		return ""
	}
	// ExitCode is -1 for a process a signal ended.
	switch code := exit.ExitCode(); {
	case code == -1 && ctxErr == nil:
		return HostKilled
	case code == 137:
		return HostExit137
	}
	return ""
}

// StackHostCause is the host-side cause of a failed in-stack check, read
// from how the sandbox says it ended, never from its output, which the
// docker CLI's error and the tests both write into: afm's time limit, a
// signal to the docker CLI, or docker's exit status. Exit 125 is docker
// failing to start the check's container, so no test ran. Anything else
// is the tests' own failure.
func StackHostCause(rc sandbox.CheckRun) string {
	switch {
	case rc.Passed:
		return ""
	case rc.TimedOut:
		return HostTimedOut
	case rc.Killed:
		return HostKilled
	case rc.Exit == 137:
		return HostExit137
	case rc.Exit == 125:
		return HostSetup
	}
	return ""
}

// hostOnly reports whether every failed check failed for a host-side cause.
func hostOnly(failed []CheckResult) bool {
	for _, c := range failed {
		if c.Host == "" {
			return false
		}
	}
	return len(failed) > 0
}

// ownFailures are the failed checks that failed on their tests: the
// builder's to fix.
func ownFailures(failed []CheckResult) []CheckResult {
	var out []CheckResult
	for _, c := range failed {
		if c.Host == "" {
			out = append(out, c)
		}
	}
	return out
}

// HostCause is why the gate stalled when every check it stalled on failed
// for a host-side cause, each cause once, in order; empty when any failed
// on its tests or the gate stalled on something else.
func (o Outcome) HostCause() string {
	if o.Passed || !hostOnly(o.Failed) || len(openFindings(o.QAFindings))+len(openFindings(o.Findings)) > 0 {
		return ""
	}
	var causes []string
	for _, c := range o.Failed {
		if !slices.Contains(causes, c.Host) {
			causes = append(causes, c.Host)
		}
	}
	return strings.Join(causes, "; ")
}
