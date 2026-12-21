package checkoutput

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
)

// Tree is a worktree's state: its HEAD commit and each changed or untracked
// file, by its git status and its contents' blob. Ignored files are left
// out, as git never commits them. Two reads with nothing changed between
// them are the same, so a check's result can stand while its tree does.
type Tree struct {
	Head  string            `json:"head"`
	Files map[string]string `json:"files,omitempty"`
}

// ReadTree is dir's state now.
func ReadTree(ctx context.Context, dir string) (Tree, error) {
	head, err := gitOut(ctx, dir, "", "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return Tree{}, fmt.Errorf("read the worktree's commit: %w", err)
	}
	out, err := gitOut(ctx, dir, "", "status", "--porcelain", "-z", "--no-renames", "--untracked-files=all")
	if err != nil {
		return Tree{}, fmt.Errorf("read the worktree's status: %w", err)
	}
	t := Tree{Head: strings.TrimSpace(head)}
	status := map[string]string{}
	var regular []string
	for _, entry := range strings.Split(out, "\x00") {
		if len(entry) <= 3 {
			continue
		}
		p := entry[3:]
		status[p] = entry[:2]
		if info, err := os.Lstat(filepath.Join(dir, p)); err == nil && info.Mode().IsRegular() {
			regular = append(regular, p)
		}
	}
	// A status alone misses a second edit to a file already changed.
	blobs, err := hashFiles(ctx, dir, regular, false)
	if err != nil {
		return Tree{}, fmt.Errorf("read the worktree's changed files: %w", err)
	}
	if len(status) > 0 {
		t.Files = make(map[string]string, len(status))
	}
	for p, s := range status {
		t.Files[p] = strings.TrimSpace(s + " " + blobs[p])
	}
	return t, nil
}

// Clean reports whether t is a commit with nothing changed on it.
func (t Tree) Clean() bool { return t.Head != "" && len(t.Files) == 0 }

// Same reports whether t and o are one state of a worktree.
func (t Tree) Same(o Tree) bool { return t.Head == o.Head && maps.Equal(t.Files, o.Files) }
