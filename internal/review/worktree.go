package review

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// snapshot is a worktree's HEAD, the ref HEAD points at, and every path git
// reports as changed or untracked, keyed by path. QA may run the repo's checks
// with any arguments, so its promise not to edit is checked here rather than
// trusted.
type snapshot struct {
	head   string
	branch string // refs/heads/<name>, or "HEAD" when detached
	paths  map[string]pathState
}

// pathState is what the builder left at one path. Status alone misses QA
// editing a file that was already modified, so the contents are recorded too.
type pathState struct {
	status string
	index  string      // the path's `ls-files -s` lines, empty if not in the index
	blob   string      // a regular file's contents, written to the object store
	link   string      // a symlink's target
	mode   os.FileMode // zero when the path is absent
}

func takeSnapshot(ctx context.Context, dir string) (snapshot, error) {
	head, err := git(ctx, dir, "rev-parse", "HEAD")
	if err != nil {
		return snapshot{}, err
	}
	branch, err := git(ctx, dir, "rev-parse", "--symbolic-full-name", "HEAD")
	if err != nil {
		return snapshot{}, err
	}
	// -z keeps paths unquoted; no renames and every untracked file, so each
	// entry is one path.
	out, err := git(ctx, dir, "status", "--porcelain", "-z", "--no-renames", "--untracked-files=all")
	if err != nil {
		return snapshot{}, err
	}
	paths := map[string]pathState{}
	for _, entry := range strings.Split(out, "\x00") {
		if len(entry) > 3 {
			paths[entry[3:]] = pathState{status: entry[:2]}
		}
	}
	if err := recordIndex(ctx, dir, paths); err != nil {
		return snapshot{}, err
	}
	if err := recordContents(ctx, dir, paths); err != nil {
		return snapshot{}, err
	}
	return snapshot{head: strings.TrimSpace(head), branch: strings.TrimSpace(branch), paths: paths}, nil
}

// recordIndex keeps each changed path's index entries, in the form
// `update-index --index-info` reads back.
func recordIndex(ctx context.Context, dir string, paths map[string]pathState) error {
	if len(paths) == 0 {
		return nil
	}
	out, err := git(ctx, dir, "ls-files", "-s", "-z")
	if err != nil {
		return err
	}
	for _, line := range strings.Split(out, "\x00") {
		_, path, ok := strings.Cut(line, "\t")
		if st, tracked := paths[path]; ok && tracked {
			st.index += line + "\x00"
			paths[path] = st
		}
	}
	return nil
}

// recordContents writes each changed file that exists into the object store,
// so the undo can put back the builder's bytes, not the last commit's.
func recordContents(ctx context.Context, dir string, paths map[string]pathState) error {
	var present []string
	for p, st := range paths {
		st, err := recordFile(dir, p, st)
		if err != nil {
			return err
		}
		paths[p] = st
		// A missing path or a submodule has no bytes to put back; a zero mode
		// counts as regular, so it is ruled out first.
		if st.mode != 0 && st.mode.IsRegular() {
			present = append(present, p)
		}
	}
	if len(present) == 0 {
		return nil
	}
	// Paths go on stdin, so no untracked set is too big for the argument
	// list; --no-filters keeps the bytes exactly as they are on disk.
	var stdin strings.Builder
	for _, p := range present {
		stdin.WriteString(quoteC(p) + "\n")
	}
	out, err := gitOutput(ctx, dir, stdin.String(), "hash-object", "-w", "--no-filters", "--stdin-paths")
	if err != nil {
		return err
	}
	blobs := strings.Fields(out)
	if len(blobs) != len(present) {
		return fmt.Errorf("snapshot: %d hashes for %d files", len(blobs), len(present))
	}
	for n, p := range present {
		st := paths[p]
		st.blob = blobs[n]
		paths[p] = st
	}
	return nil
}

// recordFile adds what is on disk at p to st: its mode, and a symlink's
// target, so QA pointing the link elsewhere is a change. A missing path keeps
// a zero mode.
func recordFile(dir, p string, st pathState) (pathState, error) {
	full := filepath.Join(dir, p)
	info, err := os.Lstat(full)
	if os.IsNotExist(err) {
		return st, nil
	}
	if err != nil {
		return st, fmt.Errorf("snapshot %s: %w", p, err)
	}
	st.mode = info.Mode()
	if st.mode&os.ModeSymlink == 0 {
		return st, nil
	}
	if st.link, err = os.Readlink(full); err != nil {
		return st, fmt.Errorf("snapshot %s: %w", p, err)
	}
	return st, nil
}

// quoteC quotes a path the way git reads one per line: as is, unless it holds
// a byte that would end or garble the line.
func quoteC(p string) string {
	if !strings.ContainsFunc(p, func(r rune) bool { return r < 0x20 || r == 0x7f || r == '"' || r == '\\' }) {
		return p
	}
	var b strings.Builder
	b.WriteByte('"')
	for i := range len(p) {
		switch c := p[i]; {
		case c == '"' || c == '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c < 0x20 || c == 0x7f:
			fmt.Fprintf(&b, "\\%03o", c)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// changedSince lists the paths whose status or contents differ from before,
// sorted.
func (s snapshot) changedSince(before snapshot) []string {
	var paths []string
	for p, st := range s.paths {
		if before.paths[p] != st {
			paths = append(paths, p)
		}
	}
	for p := range before.paths {
		if _, ok := s.paths[p]; !ok {
			paths = append(paths, p)
		}
	}
	slices.Sort(paths)
	return paths
}

// qaChanges compares the worktree with before and undoes what QA changed: HEAD
// goes back to the branch and commit it was on, a path the builder had changed
// gets the builder's contents back, and any other path returns to before's
// commit, or is removed if that commit lacks it. It returns the changed paths,
// or how HEAD moved when QA changed nothing else.
func qaChanges(ctx context.Context, dir string, before snapshot) ([]string, error) {
	after, err := takeSnapshot(ctx, dir)
	if err != nil {
		return nil, err
	}
	moved := after.head != before.head || after.branch != before.branch
	if moved {
		if err := restoreHead(ctx, dir, before); err != nil {
			return nil, err
		}
		// QA's commits now show up as staged paths and are undone below with
		// the rest.
		if after, err = takeSnapshot(ctx, dir); err != nil {
			return nil, err
		}
	}
	changed := after.changedSince(before)
	for _, p := range changed {
		if err := restorePath(ctx, dir, before, p); err != nil {
			return nil, err
		}
	}
	if moved && len(changed) == 0 {
		changed = []string{fmt.Sprintf("HEAD moved to %s at %s", after.branch, after.head)}
	}
	return changed, nil
}

// restoreHead points HEAD back at before's branch first, so the soft reset
// that drops QA's commits moves only that branch. A branch QA checked out or
// made is left where QA left it.
func restoreHead(ctx context.Context, dir string, before snapshot) error {
	if before.branch == "HEAD" {
		_, err := git(ctx, dir, "update-ref", "--no-deref", "HEAD", before.head)
		return err
	}
	if _, err := git(ctx, dir, "symbolic-ref", "HEAD", before.branch); err != nil {
		return err
	}
	_, err := git(ctx, dir, "reset", "-q", "--soft", before.head)
	return err
}

func restorePath(ctx context.Context, dir string, before snapshot, path string) error {
	if st, ok := before.paths[path]; ok {
		return restoreBuilders(ctx, dir, path, st, len(before.head))
	}
	inHead, err := git(ctx, dir, "ls-tree", "--name-only", before.head, "--", path)
	if err != nil {
		return err
	}
	if strings.TrimSpace(inHead) != "" {
		_, err := git(ctx, dir, "restore", "--source", before.head, "--staged", "--worktree", "--", path)
		return err
	}
	if _, err := git(ctx, dir, "rm", "-q", "--cached", "--ignore-unmatch", "--", path); err != nil {
		return err
	}
	return removeFile(dir, path)
}

// restoreBuilders puts back the builder's uncommitted state of one path: its
// index entries, then its file. hashLen is the repository's hash length in
// hex: 40 for SHA-1, 64 for SHA-256.
func restoreBuilders(ctx context.Context, dir, path string, st pathState, hashLen int) error {
	// A zero mode drops whatever entries QA left before the builder's go back.
	info := "0 " + strings.Repeat("0", hashLen) + "\t" + path + "\x00" + st.index
	if err := gitInput(ctx, dir, info, "update-index", "-z", "--index-info"); err != nil {
		return err
	}
	switch {
	case st.mode == 0:
		return removeFile(dir, path)
	case st.mode&os.ModeSymlink != 0:
		return restoreLink(dir, path, st.link)
	case !st.mode.IsRegular():
		return nil
	}
	body, err := git(ctx, dir, "cat-file", "blob", st.blob)
	if err != nil {
		return err
	}
	full := filepath.Join(dir, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		return fmt.Errorf("undo QA's %s: %w", path, err)
	}
	if err := os.WriteFile(full, []byte(body), st.mode.Perm()); err != nil {
		return fmt.Errorf("undo QA's %s: %w", path, err)
	}
	// WriteFile keeps an existing file's mode, so QA's chmod is undone here.
	if err := os.Chmod(full, st.mode.Perm()); err != nil {
		return fmt.Errorf("undo QA's %s: %w", path, err)
	}
	return nil
}

func restoreLink(dir, path, target string) error {
	full := filepath.Join(dir, path)
	if err := removeFile(dir, path); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		return fmt.Errorf("undo QA's %s: %w", path, err)
	}
	if err := os.Symlink(target, full); err != nil {
		return fmt.Errorf("undo QA's %s: %w", path, err)
	}
	return nil
}

func removeFile(dir, path string) error {
	if err := os.Remove(filepath.Join(dir, path)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("undo QA's %s: %w", path, err)
	}
	return nil
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	//nolint:gosec // G204: git with afm's own arguments.
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return string(out), nil
}

func gitInput(ctx context.Context, dir, stdin string, args ...string) error {
	_, err := gitOutput(ctx, dir, stdin, args...)
	return err
}

// gitOutput runs git with stdin and returns its standard output; a failure
// carries git's standard error.
func gitOutput(ctx context.Context, dir, stdin string, args ...string) (string, error) {
	//nolint:gosec // G204: git with afm's own arguments.
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(stdin)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, stderr.String())
	}
	return string(out), nil
}
