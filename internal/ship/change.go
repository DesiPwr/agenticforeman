package ship

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/naming"
)

// GitChange reads the change a worktree's branch made since base, such as
// origin/main: the subjects of its own commits, merges left out, and the
// files it changed. It is Config.Change in production.
func GitChange(base string) func(ctx context.Context, dir string) (naming.Change, error) {
	return func(ctx context.Context, dir string) (naming.Change, error) {
		if strings.HasPrefix(base, "-") {
			return naming.Change{}, fmt.Errorf("read the branch's change: refusing option-like base %q", base)
		}
		commits, err := gitLines(ctx, dir, "log", "--no-merges", "--format=%s", base+"..HEAD", "--")
		if err != nil {
			return naming.Change{}, fmt.Errorf("read the branch's commits: %w", err)
		}
		files, err := gitLines(ctx, dir, "diff", "--name-only", base+"...HEAD", "--")
		if err != nil {
			return naming.Change{}, fmt.Errorf("read the branch's files: %w", err)
		}
		return naming.Change{Commits: commits, Files: files}, nil
	}
}

// UnchangedFunc reports whether head, in the repo or worktree dir, differs
// from the base by no file, and if so head's own commit messages.
type UnchangedFunc func(ctx context.Context, dir, head string) (commits []string, unchanged bool, err error)

// GitUnchanged is UnchangedFunc against base, such as origin/main. It is
// Config.Unchanged in production.
func GitUnchanged(base string) UnchangedFunc {
	return func(ctx context.Context, dir, head string) ([]string, bool, error) {
		if strings.HasPrefix(base, "-") || strings.HasPrefix(head, "-") {
			return nil, false, fmt.Errorf("read the branch's change: refusing option-like revision %q or %q", base, head)
		}
		// A moved submodule is a change, whatever the repo's config shows.
		files, err := gitLines(ctx, dir, "diff", "--name-only", "--ignore-submodules=none", base+"..."+head, "--")
		if err != nil {
			return nil, false, fmt.Errorf("read the branch's files: %w", err)
		}
		if len(files) > 0 {
			return nil, false, nil
		}
		commits, err := gitSplit(ctx, dir, "\x00", "log", "--no-merges", "--reverse", "--format=%B%x00", base+".."+head, "--")
		if err != nil {
			return nil, false, fmt.Errorf("read the branch's commits: %w", err)
		}
		return commits, true, nil
	}
}

func gitLines(ctx context.Context, dir string, args ...string) ([]string, error) {
	return gitSplit(ctx, dir, "\n", args...)
}

// gitSplit runs git in dir and returns its output's parts around sep,
// trimmed, the empty ones left out.
func gitSplit(ctx context.Context, dir, sep string, args ...string) ([]string, error) {
	//nolint:gosec // G204: git, with each revision checked by its caller.
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	var parts []string
	for _, p := range strings.Split(string(out), sep) {
		if p = strings.TrimSpace(p); p != "" {
			parts = append(parts, p)
		}
	}
	return parts, nil
}
