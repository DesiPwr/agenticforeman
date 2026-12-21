// Package checkoutput keeps files that afm's own checks write in a ticket's
// worktree out of its commits and its pull request. A check or its stack can
// leave logs, coverage files or build output behind, and a builder's
// `git add -A` would commit them, while builders may not git rm or restore.
// So afm records what each check created or changed, refuses a commit while
// any of it is still there, putting it back itself, and drops any that was
// committed before the push.
package checkoutput

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/naming"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// EventWrote is the event a check that wrote files leaves on the run, with
// the ticket as subject and a Wrote as body.
const EventWrote = "check_wrote"

// Wrote is what one check created or changed in the worktree.
type Wrote struct {
	Check   string    `json:"check"`
	Started time.Time `json:"started"`
	Files   []File    `json:"files"`
	// Waited is the check's wait on builder commands before it started,
	// nil when it did not wait. It goes in its own event, EventWaited.
	Waited *Wait `json:"-"`
}

// File is one path a check wrote: its contents before the check and after
// it, as git blob ids. An empty Before means the check created the file.
// Written fills in the check run that wrote it last: the check's name and
// the id of its record.
type File struct {
	Path   string `json:"path"`
	Before string `json:"before,omitempty"`
	After  string `json:"after"`
	Check  string `json:"check,omitempty"`
	Run    int64  `json:"run,omitempty"`
}

// EventBuilderWrote is the event a builder's edit or shell command leaves on
// the run, with the ticket as subject and an Edit as body.
const EventBuilderWrote = "builder_wrote"

// Edit is files the builder wrote, by an edit tool or a shell command that
// is not a check, finished at At. A check runs while the builder works, so
// what it sees change is not all its own: a file the builder wrote after a
// check started is the builder's, whatever that check recorded. A shell
// command and a check never run at once in one worktree (see Run), so a
// command's look sees only its own writes.
type Edit struct {
	Agent string    `json:"agent"`
	Tool  string    `json:"tool"`
	Paths []string  `json:"paths"`
	At    time.Time `json:"at"`
}

// owns reports whether this builder write makes its paths the builder's
// against check record w.
func (ed Edit) owns(w Wrote) bool { return !ed.At.Before(w.Started) }

// snapshot is the blob of each file git reports as changed or untracked.
// Ignored files are left out: git never commits them.
type snapshot map[string]string

// Around runs fn, a check in dir, and returns the files it created or
// changed. fn runs even when the worktree cannot be read, so a check never
// goes unrun for want of a record; the error says the record is missing.
func Around(ctx context.Context, dir string, fn func()) ([]File, error) {
	// Written to the object store, so a file can be put back as it was.
	before, err := take(ctx, dir, true)
	fn()
	if err != nil {
		return nil, fmt.Errorf("before the check: %w", err)
	}
	after, err := take(ctx, dir, true)
	if err != nil {
		return nil, fmt.Errorf("after the check: %w", err)
	}
	return changes(ctx, dir, before, after)
}

// Run runs fn, the check name in dir, and returns its record: when it
// started and the files it created or changed. It first waits for the
// builder's shell commands running in dir to finish, and holds new ones
// until it is done, so what it records is its own. As with Around, fn
// always runs.
func Run(ctx context.Context, dir, name string, fn func()) (Wrote, error) {
	return RunMarked(ctx, dir, Running{Check: name}, fn)
}

// RunMarked is Run for the check m, whose mark also names the request it
// answers and its timeout, so a command it holds is told when it started,
// and a mark it leaves behind stops holding commands once its result is
// delivered or it is past its timeout.
func RunMarked(ctx context.Context, dir string, m Running, fn func()) (Wrote, error) {
	done, waited := markCheck(ctx, dir, m)
	defer done()
	started := time.Now()
	files, err := Around(ctx, dir, fn)
	return Wrote{Check: m.Check, Started: started, Files: files, Waited: waited}, err
}

// take is the blob of each changed or untracked file in dir, written to the
// object store when store is set.
func take(ctx context.Context, dir string, store bool) (snapshot, error) {
	// -z keeps paths unquoted; no renames and every untracked file, so each
	// entry is one path.
	out, err := gitOut(ctx, dir, "", "status", "--porcelain", "-z", "--no-renames", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	var present []string
	for _, entry := range strings.Split(out, "\x00") {
		if len(entry) <= 3 {
			continue
		}
		p := entry[3:]
		if info, err := os.Lstat(filepath.Join(dir, p)); err == nil && info.Mode().IsRegular() {
			present = append(present, p)
		}
	}
	return hashFiles(ctx, dir, present, store)
}

// changes are the files present after whose contents differ from before. A
// file clean before has the index's contents then.
func changes(ctx context.Context, dir string, before, after snapshot) ([]File, error) {
	var files []File
	for p, blob := range after {
		was, ok := before[p]
		if !ok {
			var err error
			if was, err = indexBlob(ctx, dir, p); err != nil {
				return nil, err
			}
		}
		if was != blob {
			files = append(files, File{Path: p, Before: was, After: blob})
		}
	}
	sortFiles(files)
	return files, nil
}

// Lister reads a run's events about one subject. *store.Store is one.
type Lister interface {
	ListSubjectEvents(ctx context.Context, runID int64, subject string, kinds ...string) ([]store.Event, error)
}

// Written is every file the ticket's checks wrote in run runID and the
// builder has not written since, sorted. A file the builder wrote after a
// check started is the builder's from then on, so that check's record of it
// counts for nothing; a record without a start predates this rule and loses
// to any builder write. A file one check wrote and the next changed again,
// with nobody in between, keeps the first check's Before, so putting it back
// undoes both.
func Written(ctx context.Context, st Lister, runID int64, key string) ([]File, error) {
	evs, err := st.ListSubjectEvents(ctx, runID, key, EventWrote, EventBuilderWrote)
	if err != nil {
		return nil, fmt.Errorf("read what %s's checks wrote: %w", key, err)
	}
	edited, err := edits(evs)
	if err != nil {
		return nil, fmt.Errorf("read what %s's builder wrote: %w", key, err)
	}
	byPath := map[string]File{}
	for _, e := range evs {
		if e.Kind != EventWrote {
			continue
		}
		var w Wrote
		if err := json.Unmarshal([]byte(e.Body), &w); err != nil {
			return nil, fmt.Errorf("read what %s's checks wrote: %w", key, err)
		}
		join(byPath, w, e.ID, edited)
	}
	files := make([]File, 0, len(byPath))
	for _, f := range byPath {
		files = append(files, f)
	}
	sortFiles(files)
	return files, nil
}

// join adds check run id's record w to byPath, leaving out each file a
// builder write owns.
func join(byPath map[string]File, w Wrote, id int64, edited map[string][]Edit) {
	for _, f := range w.Files {
		if slices.ContainsFunc(edited[f.Path], func(ed Edit) bool { return ed.owns(w) }) {
			continue
		}
		if prev, ok := byPath[f.Path]; ok && prev.After == f.Before {
			f.Before = prev.Before
		}
		f.Check, f.Run = w.Check, id
		byPath[f.Path] = f
	}
}

// edits is the builder's writes to each path, from evs.
func edits(evs []store.Event) (map[string][]Edit, error) {
	byPath := map[string][]Edit{}
	for _, e := range evs {
		if e.Kind != EventBuilderWrote {
			continue
		}
		var ed Edit
		if err := json.Unmarshal([]byte(e.Body), &ed); err != nil {
			return nil, err //nolint:wrapcheck // the caller says what it read
		}
		for _, p := range ed.Paths {
			byPath[p] = append(byPath[p], ed)
		}
	}
	return byPath, nil
}

// Present are the files still in dir as a check left them. One the builder
// has written since is its own work, so it is not among them.
func Present(ctx context.Context, dir string, files []File) ([]File, error) {
	var on []string
	for _, f := range files {
		if info, err := os.Lstat(filepath.Join(dir, f.Path)); err == nil && info.Mode().IsRegular() {
			on = append(on, f.Path)
		}
	}
	now, err := hashFiles(ctx, dir, on, false)
	if err != nil {
		return nil, err
	}
	var out []File
	for _, f := range files {
		if blob, ok := now[f.Path]; ok && blob == f.After {
			out = append(out, f)
		}
	}
	return out, nil
}

// Restore puts each file back as it was before the check: unstaged, with its
// earlier contents, or gone if the check created it.
func Restore(ctx context.Context, dir string, files []File) error {
	for _, f := range files {
		if err := unstage(ctx, dir, f.Path); err != nil {
			return err
		}
		full := filepath.Join(dir, f.Path)
		if f.Before == "" {
			if err := os.Remove(full); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("put back %s: %w", f.Path, err)
			}
			continue
		}
		body, err := gitOut(ctx, dir, "", "cat-file", "blob", f.Before)
		if err != nil {
			return fmt.Errorf("put back %s: %w", f.Path, err)
		}
		mode := os.FileMode(0o644)
		if info, err := os.Stat(full); err == nil {
			mode = info.Mode().Perm()
		}
		if err := os.WriteFile(full, []byte(body), mode); err != nil {
			return fmt.Errorf("put back %s: %w", f.Path, err)
		}
	}
	return nil
}

// unstage gives path the index entry HEAD has for it, or none.
func unstage(ctx context.Context, dir, path string) error {
	if _, err := gitOut(ctx, dir, "", "update-index", "--force-remove", "--", path); err != nil {
		return fmt.Errorf("unstage %s: %w", path, err)
	}
	entry, err := gitOut(ctx, dir, "", "ls-tree", "-z", "HEAD", "--", path)
	if err != nil || entry == "" {
		return err
	}
	if _, err := gitOut(ctx, dir, entry, "update-index", "-z", "--index-info"); err != nil {
		return fmt.Errorf("unstage %s: %w", path, err)
	}
	return nil
}

// Committed are the files the branch in dir changes since base whose
// committed contents are as a check left them.
func Committed(ctx context.Context, dir, base string, files []File) ([]File, error) {
	if len(files) == 0 {
		return nil, nil
	}
	if strings.HasPrefix(base, "-") {
		return nil, fmt.Errorf("refusing option-like base %q", base)
	}
	out, err := gitOut(ctx, dir, "", "diff", "--name-only", "-z", "--no-renames", base+"...HEAD", "--")
	if err != nil {
		return nil, err
	}
	changed := strings.Split(out, "\x00")
	var hits []File
	for _, f := range files {
		if !slices.Contains(changed, f.Path) {
			continue
		}
		blob, err := treeBlob(ctx, dir, "HEAD", f.Path)
		if err != nil {
			return nil, err
		}
		if blob == f.After {
			hits = append(hits, f)
		}
	}
	return hits, nil
}

// Drop commits files back to how base has them, with subject, leaving
// anything else staged out of the commit.
func Drop(ctx context.Context, dir, base, subject string, files []File) error {
	if len(files) == 0 {
		return nil
	}
	args := []string{"commit", "-q", "--no-verify", "-m", subject, "--only", "--"}
	for _, f := range files {
		blob, err := treeBlob(ctx, dir, base, f.Path)
		if err != nil {
			return err
		}
		if blob == "" {
			_, err = gitOut(ctx, dir, "", "rm", "-q", "-f", "--ignore-unmatch", "--", f.Path)
		} else {
			_, err = gitOut(ctx, dir, "", "checkout", base, "--", f.Path)
		}
		if err != nil {
			return fmt.Errorf("drop check output %s: %w", f.Path, err)
		}
		args = append(args, f.Path)
	}
	if _, err := gitOut(ctx, dir, "", args...); err != nil {
		return fmt.Errorf("commit dropping check output: %w", err)
	}
	return nil
}

// Dropper drops a ticket's committed check output before every push, so a
// pull request never carries it.
type Dropper struct {
	st     Lister
	runID  int64
	base   string
	shapes naming.Shapes
}

// NewDropper drops check output recorded in run runID back to base, with a
// commit subject in shapes' commit shape.
func NewDropper(st Lister, runID int64, base string, shapes naming.Shapes) *Dropper {
	return &Dropper{st: st, runID: runID, base: base, shapes: shapes}
}

// Drop commits the ticket's check output on the branch in dir back to the
// base, if the branch carries any. Its signature is a push check's.
func (d *Dropper) Drop(ctx context.Context, key, dir, _ string) error {
	written, err := Written(ctx, d.st, d.runID, key)
	if err != nil {
		return err
	}
	committed, err := Committed(ctx, dir, d.base, written)
	if err != nil {
		return fmt.Errorf("find %s's committed check output: %w", key, err)
	}
	if len(committed) == 0 {
		return nil
	}
	if err := Drop(ctx, dir, d.base, d.subject(key, committed), committed); err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	return nil
}

const dropSummary = "drop afm's check output"

// subject is the commit's subject, every field of the commit shape filled:
// its scope is the module most of the dropped files are in.
func (d *Dropper) subject(key string, dropped []File) string {
	if d.shapes.Commit == "" {
		return fmt.Sprintf("chore: %s (%s)", dropSummary, key)
	}
	paths := make([]string, len(dropped))
	for i, f := range dropped {
		paths[i] = f.Path
	}
	return strings.TrimSpace(naming.Render(d.shapes.Commit, naming.Fields{
		Type: "chore", Scope: naming.Scope(paths), Key: key, Summary: dropSummary,
	}.Filled()))
}

// Names lists the files' paths, for a message.
func Names(files []File) string {
	names := make([]string, len(files))
	for i, f := range files {
		names[i] = f.Path
	}
	return strings.Join(names, ", ")
}

func sortFiles(files []File) {
	slices.SortFunc(files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
}

// hashFiles is each path's blob id, as git would store the file's bytes.
func hashFiles(ctx context.Context, dir string, paths []string, store bool) (snapshot, error) {
	snap := snapshot{}
	if len(paths) == 0 {
		return snap, nil
	}
	// Paths go on stdin, so no untracked set is too big for the argument
	// list; --no-filters keeps the bytes exactly as they are on disk.
	var stdin strings.Builder
	for _, p := range paths {
		stdin.WriteString(quoteC(p) + "\n")
	}
	args := []string{"hash-object", "--no-filters", "--stdin-paths"}
	if store {
		args = append(args, "-w")
	}
	out, err := gitOut(ctx, dir, stdin.String(), args...)
	if err != nil {
		return nil, err
	}
	blobs := strings.Fields(out)
	if len(blobs) != len(paths) {
		return nil, fmt.Errorf("hash files: %d hashes for %d files", len(blobs), len(paths))
	}
	for i, p := range paths {
		snap[p] = blobs[i]
	}
	return snap, nil
}

// indexBlob is path's blob in the index, or empty when it has none.
func indexBlob(ctx context.Context, dir, path string) (string, error) {
	out, err := gitOut(ctx, dir, "", "ls-files", "-s", "-z", "--", path)
	if err != nil {
		return "", err
	}
	return entryBlob(out), nil
}

// treeBlob is path's blob in rev's tree, or empty when it has none.
func treeBlob(ctx context.Context, dir, rev, path string) (string, error) {
	if strings.HasPrefix(rev, "-") {
		return "", fmt.Errorf("refusing option-like revision %q", rev)
	}
	out, err := gitOut(ctx, dir, "", "ls-tree", "-z", rev, "--", path)
	if err != nil {
		return "", err
	}
	return entryBlob(out), nil
}

// entryBlob is the blob id in a `ls-files -s` or `ls-tree` entry: the
// field before the path, after the mode and, for ls-tree, the type.
func entryBlob(entry string) string {
	meta, _, ok := strings.Cut(entry, "\t")
	if !ok {
		return ""
	}
	f := strings.Fields(meta)
	if len(f) < 2 {
		return ""
	}
	if f[1] == "blob" && len(f) >= 3 {
		return f[2]
	}
	return f[1]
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

// gitOut runs git in dir with stdin, paths read literally, and returns its
// standard output; a failure carries git's standard error.
func gitOut(ctx context.Context, dir, stdin string, args ...string) (string, error) {
	//nolint:gosec // G204: git with afm's own arguments; revisions are checked by callers.
	cmd := exec.CommandContext(ctx, "git", append([]string{"--literal-pathspecs"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	cmd.Stdin = strings.NewReader(stdin)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}
