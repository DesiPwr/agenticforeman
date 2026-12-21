package github

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/cmdout"
)

var (
	// ErrRejected means the remote refused a push, usually because the branch
	// moved there. afm never forces past it; the caller decides what next.
	ErrRejected = errors.New("push rejected by the remote")
	// ErrHistoryRewrite means afm refused to run a git command that could
	// rewrite or delete published history.
	ErrHistoryRewrite = errors.New("refused: rebase, force push and branch deletion are never issued")
	// ErrMergeRefused means GitHub itself would not merge a pull request,
	// such as when its head moved after it was checked. Nothing changed.
	ErrMergeRefused = errors.New("GitHub refused the merge")
)

var branchPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)

// Push publishes branch to remote as a plain fast-forward. It never forces:
// if the remote has moved on, it returns ErrRejected and leaves the remote as
// it is.
func Push(ctx context.Context, dir, remote, branch string) error {
	if !branchPattern.MatchString(branch) {
		return fmt.Errorf("push: %q is not a branch name afm pushes", branch)
	}
	ref := "refs/heads/" + branch
	out, err := gitSafe(ctx, dir, "push", "--porcelain", remote, ref+":"+ref)
	if err != nil {
		if strings.Contains(out, "[rejected]") || strings.Contains(out, "[remote rejected]") {
			return fmt.Errorf("push %s: %w: %s", branch, ErrRejected, cmdout.Why(out))
		}
		if notMergeable.MatchString(cmdout.Strip(out)) {
			return fmt.Errorf("push %s: %w: %s", branch, ErrNotMergeable, cmdout.Why(out))
		}
		refused, why := hookRefusal(ctx, dir, branch, out)
		switch {
		case refused != nil:
			return refused
		case why != "":
			return fmt.Errorf("push %s: %s: %w", branch, why, err)
		}
		return fmt.Errorf("push %s: %w", branch, err)
	}
	return nil
}

// gitSafe is the only way this package runs git. It refuses any command that
// could rewrite or delete history before git sees it.
func gitSafe(ctx context.Context, dir string, args ...string) (string, error) {
	if err := refuseHistoryRewrite(args); err != nil {
		return "", err
	}
	//nolint:gosec // G204: git with afm's own arguments, checked just above.
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		return text, fmt.Errorf("git %s: %w: %s", args[0], err, cmdout.Why(text))
	}
	return text, nil
}

// refuseHistoryRewrite returns ErrHistoryRewrite for a rebase (alone or as
// part of pull), and for a push that forces, mirrors, prunes or deletes,
// including by refspec ("+src:dst" forces, ":dst" deletes).
func refuseHistoryRewrite(args []string) error {
	sub, rest := subcommand(args)
	switch sub {
	case "rebase":
		return fmt.Errorf("git rebase: %w", ErrHistoryRewrite)
	case "pull":
		for _, a := range rest {
			if a == "--rebase" || strings.HasPrefix(a, "--rebase=") || a == "-r" {
				return fmt.Errorf("git pull %s: %w", a, ErrHistoryRewrite)
			}
		}
	case "push":
		for _, a := range rest {
			if forcing(a) {
				return fmt.Errorf("git push %s: %w", a, ErrHistoryRewrite)
			}
		}
	}
	return nil
}

func forcing(arg string) bool {
	switch {
	case arg == "-f", arg == "-d", arg == "--mirror", arg == "--delete", arg == "--prune":
		return true
	case strings.HasPrefix(arg, "--force"):
		return true
	case strings.HasPrefix(arg, "+"), strings.HasPrefix(arg, ":"):
		return true
	}
	return false
}

// subcommand skips git's own options ("-c x=y", "-C dir") to find the command.
func subcommand(args []string) (string, []string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "-c" || a == "-C" {
			i++
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		return a, args[i+1:]
	}
	return "", nil
}
