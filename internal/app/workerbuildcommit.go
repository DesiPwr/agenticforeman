package app

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/commitcheck"
	"github.com/DesiPwr/agenticforeman/internal/fleet"
	"github.com/DesiPwr/agenticforeman/internal/naming"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// undoUnshaped takes back the builder's own new commits whose subjects are
// out of the grant's commit template, keeping their work staged, so afm
// commits that work again in the shape before the push: a repo's
// naming check would refuse them, and a pushed commit cannot be reworded.
// Commits already on the remote's branch are not new, so they stay.
func undoUnshaped(ctx context.Context, dir string, g workerproto.WorkGrant) error {
	if g.CommitTemplate == "" {
		return nil
	}
	c := commitcheck.New("origin/"+g.Plan.Base, "origin", naming.Shapes{Commit: g.CommitTemplate})
	err := c.Check(ctx, g.Ticket.Key, dir, g.Plan.Branch)
	var refused *commitcheck.Refused
	if !errors.As(err, &refused) {
		return err //nolint:wrapcheck // commitcheck names the branch
	}
	if err := c.Undo(ctx, dir, g.Plan.Branch, refused); err != nil {
		return fmt.Errorf("reword the builder's commits: %w (refused because %w)", err, refused)
	}
	return nil
}

// pushedOutOfShape holds the ticket for a person when commits already
// pushed on its branch since the base are out of the grant's commit
// template: rewording them needs a force push, which afm never does, so
// no builder can fix them. It names each one.
func pushedOutOfShape(ctx context.Context, dir string, g workerproto.WorkGrant) error {
	if g.CommitTemplate == "" {
		return nil
	}
	pushed := "refs/remotes/origin/" + g.Plan.Branch
	if !hasRef(ctx, dir, pushed) {
		return nil // never pushed: every commit is new, and undoUnshaped rewords it
	}
	lines, err := gitLinesIn(ctx, dir, "log", "--first-parent", "--no-merges", "--format=%H %s",
		"origin/"+g.Plan.Base+".."+pushed, "--")
	if err != nil {
		return err
	}
	shapes := naming.Shapes{Commit: g.CommitTemplate}
	var bad []string
	for _, l := range lines {
		hash, subject, _ := strings.Cut(l, " ")
		if !shapes.CommitMatches(g.Ticket.Key, subject) {
			bad = append(bad, fmt.Sprintf("%s %q", hash[:min(12, len(hash))], subject))
		}
	}
	if len(bad) == 0 {
		return nil
	}
	return fmt.Errorf("%w: commits already pushed on %s are out of the repo's commit shape %s: %s; "+
		"rewording them needs a force push, which afm never does, so a person decides how the branch is fixed",
		fleet.ErrHeld, g.Plan.Branch, g.CommitTemplate, strings.Join(bad, ", "))
}

// hasRef reports whether ref names a commit in dir.
func hasRef(ctx context.Context, dir, ref string) bool {
	return gitOut(ctx, dir, "rev-parse", "--verify", "--quiet", ref) == nil
}

// commitSubject is the subject afm commits the builder's staged work
// under: the grant's commit template, its type and scope read from the
// branch's change, its commits on the base and the files it changes,
// staged ones included, as a pull request title's are. A grant with no
// template keeps the subject afm always gave.
func commitSubject(ctx context.Context, dir string, g workerproto.WorkGrant) (string, error) {
	if g.CommitTemplate == "" {
		return fmt.Sprintf("feat: %s %s", g.Ticket.Key, g.Ticket.Title), nil
	}
	base := "origin/" + g.Plan.Base
	commits, err := gitLinesIn(ctx, dir, "log", "--no-merges", "--format=%s", base+"..HEAD", "--")
	if err != nil {
		return "", err
	}
	files, err := gitLinesIn(ctx, dir, "diff", "--cached", "--name-only", base, "--")
	if err != nil {
		return "", err
	}
	ch := naming.Change{Commits: commits, Files: files}
	return naming.Shapes{Commit: g.CommitTemplate}.CommitSubject(g.Ticket.Key, g.Ticket.Title, ch), nil
}

// gitLinesIn is git's output in dir, one entry a line, blank lines left out.
func gitLinesIn(ctx context.Context, dir string, args ...string) ([]string, error) {
	//nolint:gosec // G204: git with arguments afm writes, in the ticket's own worktree.
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s in %s: %w", args[0], dir, err)
	}
	var lines []string
	for l := range strings.SplitSeq(string(out), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	return lines, nil
}
