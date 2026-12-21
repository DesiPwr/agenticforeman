package setup

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"os/exec"
	"time"
)

// DefaultTimeout caps one check or fix, so a command that waits on
// something never there does not hold setup up for good.
const DefaultTimeout = 2 * time.Minute

// Shell runs commands with sh -c in Dir, with Env added to the process's
// environment. Output is thrown away, as it may hold a credential, and
// there is no input, so a command can never ask the person for one.
type Shell struct {
	Dir     string
	Env     []string
	Timeout time.Duration // zero is DefaultTimeout
}

// Run runs command and reports whether it succeeded.
func (s Shell) Run(ctx context.Context, command string) error {
	ctx, cancel := context.WithTimeout(ctx, cmp.Or(s.Timeout, DefaultTimeout))
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", command) //nolint:gosec // G204: afm's own checks and the operator's pack
	cmd.Dir = s.Dir
	cmd.Env = append(os.Environ(), s.Env...)
	// A command's children may keep its pipes open; with no pipes there is
	// nothing to wait on once it is stopped.
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", command, err)
	}
	return nil
}
