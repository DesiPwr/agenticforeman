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

func gitLines(ctx context.Context, dir string, args ...string) ([]string, error) {
	//nolint:gosec // G204: git, with the base checked in GitChange.
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	var lines []string
	for _, l := range strings.Split(string(out), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	return lines, nil
}
