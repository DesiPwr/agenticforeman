// Package commitcheck holds a branch's new commit subjects to the repo's
// commit template before every push (docs/design.md, Quality gates). The
// builder is told the shape, but only a check before the push makes it hold.
package commitcheck

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/naming"
)

// ErrSubject means a new commit's subject is not in the commit template's
// shape.
var ErrSubject = errors.New("commit subject not in the repo's shape")

// Refused is the error Check returns for subjects out of shape. It wraps
// ErrSubject.
type Refused struct {
	Key      string
	Template string
	Subjects []string // newest first
}

func (r *Refused) Error() string {
	quoted := make([]string, len(r.Subjects))
	for i, s := range r.Subjects {
		quoted[i] = fmt.Sprintf("%q", s)
	}
	return fmt.Sprintf("%v: %s; each commit subject must be shaped %s (KEY is %s)",
		ErrSubject, strings.Join(quoted, ", "), r.Template, r.Key)
}

func (r *Refused) Unwrap() error { return ErrSubject }

// Checker checks one run's branches against its commit template.
type Checker struct {
	base   string
	remote string
	shapes naming.Shapes
}

// New returns a checker comparing branches with base, such as origin/main.
// A commit already on remote's copy of the branch is not new, so it is not
// checked: it cannot be rewritten without a force push.
func New(base, remote string, shapes naming.Shapes) *Checker {
	return &Checker{base: base, remote: remote, shapes: shapes}
}

// Check returns a *Refused naming each new commit whose subject is out of
// shape, and the template. Merge commits are not checked: git or afm writes
// their subjects. It fails closed: a branch it cannot read is refused too.
func (c *Checker) Check(ctx context.Context, key, dir, branch string) error {
	if c.shapes.Commit == "" {
		return nil
	}
	commits, err := c.newCommits(ctx, dir, branch)
	if err != nil {
		return fmt.Errorf("commit check %s: %w", branch, err)
	}
	var bad []string
	for _, cm := range commits {
		if !cm.merge && !c.shapes.CommitMatches(key, cm.subject) {
			bad = append(bad, cm.subject)
		}
	}
	if len(bad) == 0 {
		return nil
	}
	return &Refused{Key: key, Template: c.shapes.Commit, Subjects: bad}
}

// Undo takes branch back to just before its oldest refused commit, keeping
// that commit's work and every later one's staged, so the builder can commit
// it again in shape. Builders may not reset, so afm does it. A merge after
// that commit would be flattened into the work, so Undo refuses instead.
func (c *Checker) Undo(ctx context.Context, dir, branch string, r *Refused) error {
	commits, err := c.newCommits(ctx, dir, branch)
	if err != nil {
		return fmt.Errorf("undo commits on %s: %w", branch, err)
	}
	oldest := -1
	for i, cm := range commits {
		if !cm.merge && !c.shapes.CommitMatches(r.Key, cm.subject) {
			oldest = i
		}
	}
	if oldest < 0 {
		return fmt.Errorf("undo commits on %s: no commit is out of shape now", branch)
	}
	for _, cm := range commits[:oldest] {
		if cm.merge {
			return fmt.Errorf("undo commits on %s: merge %q comes after %q, and undoing would flatten it",
				branch, cm.subject, commits[oldest].subject)
		}
	}
	if _, err := gitOut(ctx, dir, "reset", "-q", "--soft", commits[oldest].hash+"^"); err != nil {
		return fmt.Errorf("undo commits on %s: %w", branch, err)
	}
	return nil
}

// Tree is the tree HEAD in dir commits, so a rewrite can be held to the
// work that was checked.
func Tree(ctx context.Context, dir string) (string, error) {
	out, err := gitOut(ctx, dir, "rev-parse", "HEAD^{tree}")
	if err != nil {
		return "", fmt.Errorf("read the tree: %w", err)
	}
	return strings.TrimSpace(out), nil
}

// Tree is Tree, for callers that take a *Checker as their commit rewriter.
func (c *Checker) Tree(ctx context.Context, dir string) (string, error) { return Tree(ctx, dir) }

type commitInfo struct {
	hash    string
	subject string
	merge   bool
}

// newCommits are branch's commits along its first parents that neither the
// base nor the remote's copy of the branch has, newest first.
func (c *Checker) newCommits(ctx context.Context, dir, branch string) ([]commitInfo, error) {
	if strings.HasPrefix(c.base, "-") || strings.HasPrefix(branch, "-") {
		return nil, fmt.Errorf("refusing option-like revision %q or %q", c.base, branch)
	}
	args := []string{"log", "--first-parent", "-z", "--format=%H%x1f%P%x1f%s", branch, "^" + c.base}
	remote := "refs/remotes/" + c.remote + "/" + branch
	if _, err := gitOut(ctx, dir, "rev-parse", "--verify", "--quiet", remote); err == nil {
		args = append(args, "^"+remote)
	}
	out, err := gitOut(ctx, dir, append(args, "--")...)
	if err != nil {
		return nil, err
	}
	var commits []commitInfo
	for _, rec := range strings.Split(out, "\x00") {
		f := strings.SplitN(strings.TrimPrefix(rec, "\n"), "\x1f", 3)
		if len(f) != 3 {
			continue
		}
		commits = append(commits, commitInfo{hash: f[0], subject: f[2], merge: strings.Contains(f[1], " ")})
	}
	return commits, nil
}

func gitOut(ctx context.Context, dir string, args ...string) (string, error) {
	//nolint:gosec // G204: git with revisions checked in newCommits.
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}
