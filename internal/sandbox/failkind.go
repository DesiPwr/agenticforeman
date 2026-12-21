package sandbox

import (
	"errors"
	"strings"
)

// What failed when a sandbox could not be made, so the conductor knows a
// hold as afm's own fault without reading the error's text, whatever step
// was under way when it met it.
var (
	// ErrWorktree means the ticket's worktree could not be made.
	ErrWorktree = errors.New("the worktree could not be made")
	// ErrStack means the ticket's stack would not come up.
	ErrStack = errors.New("the stack would not come up")
	// ErrDocker means Docker's daemon could not be reached.
	ErrDocker = errors.New("docker is not running")
)

// marked is an error marked as one of the failures above. Its text is the
// error's own, so stall reasons read as before.
type marked struct {
	error
	kind error
}

func (e marked) Unwrap() error { return e.error }

func (e marked) Is(target error) bool { return target == e.kind }

// mark marks err as kind; nil stays nil.
func mark(err, kind error) error {
	if err == nil {
		return nil
	}
	return marked{error: err, kind: kind}
}

// dockerDown are what the docker CLI says when its daemon is out of reach,
// on Linux and macOS, and on Windows.
var dockerDown = []string{"Cannot connect to the Docker daemon", "error during connect"}

// dockerFailed marks err, a docker command's failure, as ErrDocker when its
// stderr says the daemon is out of reach.
func dockerFailed(err error, stderr string) error {
	for _, s := range dockerDown {
		if strings.Contains(stderr, s) {
			return mark(err, ErrDocker)
		}
	}
	return err
}
