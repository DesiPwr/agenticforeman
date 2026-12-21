package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/safeenv"
	"github.com/DesiPwr/agenticforeman/internal/testcmd"
)

// localTestCap is the longest afm lets one failing test of a red base run
// on its own machine: a test that hangs here is no flake.
const localTestCap = 10 * time.Minute

// testAt runs test in pkg with o's one-test command, in a worktree of o's
// clone at commit sha, and says whether it passed. The worktree is removed
// after. A run with no one-test command, or a commit afm cannot check out,
// is an error: afm then cannot say the test passes.
func testAt(ctx context.Context, o cli.RunOptions, sha, test, pkg string) (bool, error) {
	if o.TestCommand == "" {
		return false, errors.New("the run has no one-test command")
	}
	t, err := testcmd.Parse(o.TestCommand)
	if err != nil {
		return false, fmt.Errorf("the run's one-test command: %w", err)
	}
	command, err := t.Fill(test, pkg)
	if err != nil {
		return false, fmt.Errorf("the run's one-test command: %w", err)
	}
	if gitOut(ctx, o.Repo, "cat-file", "-e", sha+"^{commit}") != nil {
		if err := gitOut(ctx, o.Repo, "fetch", "--quiet", cmp.Or(o.Remote, "origin"), sha); err != nil {
			return false, err
		}
	}
	dir, err := os.MkdirTemp("", "afm-retest-")
	if err != nil {
		return false, fmt.Errorf("make a worktree directory: %w", err)
	}
	defer os.RemoveAll(dir) //nolint:errcheck // a temporary directory
	if err := gitOut(ctx, o.Repo, "worktree", "add", "--quiet", "--detach", dir, sha); err != nil {
		return false, err
	}
	defer gitOut(context.WithoutCancel(ctx), o.Repo, "worktree", "remove", "--force", dir) //nolint:errcheck // best effort; prune clears it
	return runLocal(ctx, dir, command)
}

// runLocal runs command in dir as the review gate runs a check: with sh, no
// afm keys, in its own process group so the cap kills whatever it started.
func runLocal(ctx context.Context, dir, command string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, localTestCap)
	defer cancel()
	//nolint:gosec // G204: the run's own one-test command, filled by testcmd.
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	cmd.Dir = dir
	cmd.Env = safeenv.Without(os.Environ())
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return true, nil
	case ctx.Err() != nil:
		return false, nil
	case errors.As(err, &exit):
		return false, nil
	}
	return false, fmt.Errorf("run %s: %w", command, err)
}

// gitOut runs git in dir, its output in the error when it fails.
func gitOut(ctx context.Context, dir string, args ...string) error {
	//nolint:gosec // G204: git with afm's own arguments; sha is the commit GitHub named.
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}
