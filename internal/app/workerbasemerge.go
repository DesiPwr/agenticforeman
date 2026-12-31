package app

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// mergeMovedBase merges the grant's base into the branch in dir before its
// builder runs, for a round on a pull request whose base moved:
// the builder is told not to commit, so it cannot merge the base itself,
// and without the merge the round pushes the same head and the pull
// request still conflicts. It is a merge commit, never a rebase, so the
// push stays a fast-forward of the branch. Files in conflict are left
// marked for the builder and listed.
func mergeMovedBase(ctx context.Context, dir string, g workerproto.WorkGrant) ([]string, error) {
	if g.Earlier == nil || !g.Earlier.MergeBase {
		return nil, nil
	}
	base := "origin/" + g.Plan.Base
	msg := fmt.Sprintf("Merge %s into %s", base, g.Plan.Branch)
	mergeErr := gitOut(ctx, dir, "merge", "--no-ff", "--no-edit", "-m", msg, base)
	conflicts, err := gitLinesIn(ctx, dir, "diff", "--name-only", "--diff-filter=U")
	if err != nil {
		return nil, err
	}
	if mergeErr != nil && len(conflicts) == 0 {
		return nil, fmt.Errorf("merge %s into %s: %w", base, g.Plan.Branch, mergeErr)
	}
	return conflicts, nil
}

// mergeNote tells the builder the base was merged in and which files it
// is to resolve; "" when the merge left none.
func mergeNote(g workerproto.WorkGrant, conflicts []string) string {
	if len(conflicts) == 0 {
		return ""
	}
	return fmt.Sprintf("\nThe base branch %s moved, so afm merged it into this branch before you began. "+
		"The merge conflicts in: %s. First resolve the conflicts in those files so both sides' intent is kept, "+
		"leaving no conflict markers, then carry on. afm commits the merge for you as a merge commit: "+
		"never abort the merge, rebase, reset or force push.\n", g.Plan.Base, strings.Join(conflicts, ", "))
}

// checkResolved fails a round whose builder left any of conflicts still
// marked, or undid the merge, naming the files: afm never commits conflict
// markers, nor pushes a round whose pull request would still conflict.
func checkResolved(ctx context.Context, dir string, g workerproto.WorkGrant, conflicts []string) error {
	if len(conflicts) == 0 {
		return nil
	}
	var left []string
	for _, f := range conflicts {
		marked, err := hasConflictMarkers(filepath.Join(dir, f))
		if err != nil {
			return err
		}
		if marked {
			left = append(left, f)
		}
	}
	if len(left) > 0 {
		return fmt.Errorf("afm merged origin/%s into %s, and the builder left conflicts unresolved in %s",
			g.Plan.Base, g.Plan.Branch, strings.Join(left, ", "))
	}
	// A builder that committed the merge itself left it done too.
	if !hasRef(ctx, dir, "MERGE_HEAD") && gitOut(ctx, dir, "merge-base", "--is-ancestor", "origin/"+g.Plan.Base, "HEAD") != nil {
		return fmt.Errorf("afm merged origin/%s into %s, conflicting in %s, and the builder undid the merge",
			g.Plan.Base, g.Plan.Branch, strings.Join(conflicts, ", "))
	}
	return nil
}

// hasConflictMarkers reports whether the file at path still holds a
// conflict's opening or closing marker. A file the builder deleted holds
// none.
func hasConflictMarkers(path string) (bool, error) {
	f, err := os.Open(path) //nolint:gosec // G304: a file git listed in the ticket's own worktree.
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read %s for conflict markers: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<24)
	for sc.Scan() {
		if l := sc.Text(); strings.HasPrefix(l, "<<<<<<< ") || strings.HasPrefix(l, ">>>>>>> ") {
			return true, nil
		}
	}
	if err := sc.Err(); err != nil {
		return false, fmt.Errorf("read %s for conflict markers: %w", path, err)
	}
	return false, nil
}
