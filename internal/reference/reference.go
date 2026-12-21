// Package reference gives agents read-only copies of the reference repos a
// pack lists: repos a ticket's criteria lean on, such as a prototypes repo,
// that builders, QA and the architect may read but never change. A copy is
// the repo's files at one commit, exported with the operator's own git,
// with no .git and no write permission, kept outside every worktree so it
// can never be committed or pushed.
package reference

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// fetchLimit is the longest a fetch for a missing ref may take.
const fetchLimit = 2 * time.Minute

// Repo is one reference repo a pack lists: its GitHub name, owner/name, the
// local clone it is read from, and the ref it is pinned to, if any.
type Repo struct {
	Repo string
	Path string
	Ref  string
}

// Mention is a repo and ref a ticket's text names.
type Mention struct {
	Repo string
	Ref  string
}

// Want is a listed repo and the ref one ticket needs it at. Named says the
// ticket named the ref, rather than the pack's pin or the clone's HEAD.
type Want struct {
	Repo  Repo
	Ref   string
	Named bool
}

// Checked is a read-only copy made: the repo, the ref asked for, the commit
// it resolved to and the directory holding its files.
type Checked struct {
	Repo   string
	Ref    string
	Commit string
	Dir    string
}

// mentionRE matches owner/name followed by " at <commit>" or "@<ref>". After
// " at " only a commit hash counts, so prose such as "internal/hub at the
// top" names nothing. A GitHub owner holds no dot, and the match starts at
// a word's start, so a Go module such as golang.org/x/tools@v0.1.0 names no
// repo either.
var mentionRE = regexp.MustCompile(`(?:^|[^A-Za-z0-9_./-])([A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9][A-Za-z0-9_.-]*)(?:\s+at\s+([0-9a-f]{7,40})\b|@([A-Za-z0-9][A-Za-z0-9._/-]*[A-Za-z0-9]))`)

// Named are the repos and refs text names, each once, in order.
func Named(text string) []Mention {
	var out []Mention
	for _, m := range mentionRE.FindAllStringSubmatch(text, -1) {
		mn := Mention{Repo: m[1], Ref: m[2] + m[3]}
		if !contains(out, mn) {
			out = append(out, mn)
		}
	}
	return out
}

func contains(ms []Mention, m Mention) bool {
	for _, o := range ms {
		if strings.EqualFold(o.Repo, m.Repo) && o.Ref == m.Ref {
			return true
		}
	}
	return false
}

// For is each listed repo at the ref text names for it, else its pin, else
// its clone's HEAD; and the repos text names that are not listed. GitHub
// names are not case sensitive, so neither is the match.
func For(text string, listed []Repo) ([]Want, []Mention) {
	named := Named(text)
	wants := make([]Want, 0, len(listed))
	for _, r := range listed {
		wants = append(wants, want(text, named, r))
	}
	var unlisted []Mention
	for _, m := range named {
		if !isListed(listed, m.Repo) {
			unlisted = append(unlisted, m)
		}
	}
	return wants, unlisted
}

// want is r at the ref text names for it by owner/name, else by its short
// name, else its pin, else its clone's HEAD.
func want(text string, named []Mention, r Repo) Want {
	for _, m := range named {
		if strings.EqualFold(m.Repo, r.Repo) {
			return Want{Repo: r, Ref: m.Ref, Named: true}
		}
	}
	if ref := shortNamed(text, r.Repo); ref != "" {
		return Want{Repo: r, Ref: ref, Named: true}
	}
	if r.Ref == "" {
		return Want{Repo: r, Ref: "HEAD"}
	}
	return Want{Repo: r, Ref: r.Ref}
}

// shortNamed is the commit text names for repo by its short name, the part
// after the slash, as ticket writers do in prose: "prototypes commit
// ff0a78ee", "the prototypes repo at ff0a78ee", "prototype ff0a78ee". The
// name is matched in any case, with or without a trailing "s", and the
// commit may follow it by up to three words. Only a listed repo is looked
// for this way, so a short name never names an unlisted one; a name joined
// to an owner by a slash is left to mentionRE.
func shortNamed(text, repo string) string {
	short := strings.TrimSuffix(strings.ToLower(repo[strings.LastIndex(repo, "/")+1:]), "s")
	if short == "" {
		return ""
	}
	re := regexp.MustCompile(`(?:^|[^A-Za-z0-9_./-])(?i:` + regexp.QuoteMeta(short) + `s?)` +
		`(?:[^\w\n]+[\w-]+){0,3}?[^\w\n]+([0-9a-f]{7,40})\b`)
	if m := re.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	return ""
}

func isListed(listed []Repo, repo string) bool {
	for _, r := range listed {
		if strings.EqualFold(r.Repo, repo) {
			return true
		}
	}
	return false
}

// Checkout makes w's read-only copy under root, at root/owner/name/commit,
// and returns it. A copy of one commit never changes, so one already made
// is reused. A ref the clone lacks is fetched once from its remote.
func Checkout(ctx context.Context, root string, w Want) (Checked, error) {
	commit, err := resolve(ctx, w.Repo.Path, w.Ref)
	if err != nil {
		return Checked{}, fmt.Errorf("reference repo %s at %s: %w", w.Repo.Repo, w.Ref, err)
	}
	c := Checked{Repo: w.Repo.Repo, Ref: w.Ref, Commit: commit, Dir: filepath.Join(root, filepath.FromSlash(w.Repo.Repo), commit)}
	if _, err := os.Stat(c.Dir); err == nil {
		return c, nil
	}
	if err := export(ctx, w.Repo.Path, commit, c.Dir); err != nil {
		return Checked{}, fmt.Errorf("reference repo %s at %s: %w", w.Repo.Repo, w.Ref, err)
	}
	return c, nil
}

// commitRE matches a ref that is a commit hash, which never moves.
var commitRE = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

// resolve is ref's full commit in the clone at dir. A branch or HEAD moves
// on the remote as pull requests merge, so it is read from the remote when
// the clone has one, never from the clone's last fetch. A commit
// is fetched only when the clone lacks it.
func resolve(ctx context.Context, dir, ref string) (string, error) {
	if !commitRE.MatchString(ref) && hasOrigin(ctx, dir) {
		commit, found, err := remoteCommit(ctx, dir, ref)
		if err != nil || found {
			return commit, err
		}
	}
	return localCommit(ctx, dir, ref)
}

// hasOrigin reports whether the clone at dir has a remote to fetch from.
func hasOrigin(ctx context.Context, dir string) bool {
	_, err := git(ctx, dir, nil, "remote", "get-url", "origin")
	return err == nil
}

// remoteCommit is the commit ref names on the clone's remote now, fetched
// into the clone; found is false when the remote has no such HEAD, branch
// or tag, as for a ref only the clone has.
func remoteCommit(ctx context.Context, dir, ref string) (string, bool, error) {
	fctx, cancel := context.WithTimeout(ctx, fetchLimit)
	defer cancel()
	out, err := git(fctx, dir, nil, "ls-remote", "origin", ref)
	if err != nil {
		return "", false, fmt.Errorf("read %s from the clone's remote: %w", ref, err)
	}
	commit, name := remoteRef(string(out), ref)
	if commit == "" {
		return "", false, nil
	}
	if _, err := git(fctx, dir, nil, "fetch", "--quiet", "--no-write-fetch-head", "origin", name); err != nil {
		return "", false, fmt.Errorf("fetch %s into the clone at %s: %w", ref, dir, err)
	}
	if _, err := git(ctx, dir, nil, "rev-parse", "--verify", "--quiet", commit+"^{commit}"); err != nil {
		return "", false, fmt.Errorf("the clone at %s lacks %s's commit %s, even after a fetch", dir, ref, commit)
	}
	return commit, true, nil
}

// remoteRef is ref's commit and full name among ls-remote's lines: HEAD or
// a full ref name itself, else the branch, else the tag's commit.
func remoteRef(lines, ref string) (string, string) {
	refs := map[string]string{}
	for line := range strings.Lines(lines) {
		if commit, name, ok := strings.Cut(strings.TrimSpace(line), "\t"); ok {
			refs[name] = commit
		}
	}
	names := []string{"refs/heads/" + ref, "refs/tags/" + ref + "^{}", "refs/tags/" + ref}
	if ref == "HEAD" || strings.HasPrefix(ref, "refs/") {
		names = []string{ref}
	}
	for _, name := range names {
		if c, ok := refs[name]; ok {
			return c, strings.TrimSuffix(name, "^{}")
		}
	}
	return "", ""
}

// allBranches fetches every branch and tag of the remote, whatever the
// clone's own refspec says: a clone made with --single-branch fetches only
// the default branch, so a commit on any other was never found.
var allBranches = []string{"+refs/heads/*:refs/remotes/origin/*", "+refs/tags/*:refs/tags/*"}

// localCommit is ref's full commit in the clone at dir, fetching it first
// when the clone lacks it: by name, which serves a full commit or a ref,
// then every branch of the remote, as a remote never serves an abbreviated
// commit by name. When it is on none, the error names the branches tried.
func localCommit(ctx context.Context, dir, ref string) (string, error) {
	if commit, ok := revParse(ctx, dir, ref); ok {
		return commit, nil
	}
	fctx, cancel := context.WithTimeout(ctx, fetchLimit)
	defer cancel()
	_, byName := git(fctx, dir, nil, "fetch", "--quiet", "--no-write-fetch-head", "origin", ref)
	if commit, ok := revParse(ctx, dir, ref); ok {
		return commit, nil
	}
	args := append([]string{"fetch", "--quiet", "--no-write-fetch-head", "origin"}, allBranches...)
	if _, err := git(fctx, dir, nil, args...); err != nil {
		return "", fmt.Errorf("the clone at %s has no such ref, and %s could not be fetched: %w", dir, ref, errors.Join(byName, err))
	}
	if commit, ok := revParse(ctx, dir, ref); ok {
		return commit, nil
	}
	return "", fmt.Errorf("the clone at %s has no such ref, and %s could not be fetched from any of the remote's branches tried (%s)",
		dir, ref, remoteBranches(ctx, dir))
}

// remoteBranches names the remote's branches the clone holds, as fetched
// by allBranches, for an error to say where a commit was looked for.
func remoteBranches(ctx context.Context, dir string) string {
	out, err := git(ctx, dir, nil, "for-each-ref", "--format=%(refname:lstrip=3)", "refs/remotes/origin/")
	if err != nil {
		return "the branches could not be listed: " + err.Error()
	}
	var names []string
	for line := range strings.Lines(string(out)) {
		if name := strings.TrimSpace(line); name != "" && name != "HEAD" {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return "the remote has none"
	}
	return strings.Join(names, ", ")
}

// revParse is ref's full commit in the clone at dir, if it has it.
func revParse(ctx context.Context, dir, ref string) (string, bool) {
	out, err := git(ctx, dir, nil, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(out)), true
}

// export writes commit's files to dest, read-only, through a temporary
// directory beside it, so a copy cut short is never taken for a whole one.
func export(ctx context.Context, src, commit, dest string) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o750); err != nil {
		return fmt.Errorf("make %s: %w", filepath.Dir(dest), err)
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dest), ".partial-")
	if err != nil {
		return fmt.Errorf("make a directory for the copy: %w", err)
	}
	var archive bytes.Buffer
	if _, err := git(ctx, src, &archive, "archive", "--format=tar", commit); err != nil {
		_ = os.RemoveAll(tmp)
		return fmt.Errorf("export %s: %w", commit, err)
	}
	if err := untar(&archive, tmp); err != nil {
		_ = os.RemoveAll(tmp)
		return err
	}
	if err := readOnly(tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		if _, statErr := os.Stat(dest); statErr == nil {
			return nil // another ticket made the same copy first
		}
		return fmt.Errorf("keep the copy: %w", err)
	}
	return nil
}

// untar writes the regular files, directories and links of the archive in
// r under dir, refusing any entry that would land outside it.
func untar(r io.Reader, dir string) error {
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read the export: %w", err)
		}
		path := filepath.Join(dir, filepath.FromSlash(h.Name))
		if !strings.HasPrefix(path, filepath.Clean(dir)+string(filepath.Separator)) {
			return fmt.Errorf("the export holds %q, outside its directory", h.Name)
		}
		if err := writeEntry(tr, h, path); err != nil {
			return err
		}
	}
}

func writeEntry(r io.Reader, h *tar.Header, path string) error {
	switch h.Typeflag {
	case tar.TypeDir:
		return mkdir(path)
	case tar.TypeSymlink:
		if err := mkdir(filepath.Dir(path)); err != nil {
			return err
		}
		if err := os.Symlink(h.Linkname, path); err != nil {
			return fmt.Errorf("write %s: %w", path, err)
		}
		return nil
	case tar.TypeReg:
		if err := mkdir(filepath.Dir(path)); err != nil {
			return err
		}
		//nolint:gosec // G304: path was checked to lie inside the copy's directory.
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
		if err != nil {
			return fmt.Errorf("write %s: %w", path, err)
		}
		//nolint:gosec // G110: the archive is the operator's own repo at one commit.
		_, err = io.Copy(f, r)
		return errors.Join(err, f.Close())
	}
	return nil // a pax header or anything else git archive adds carries no file
}

func mkdir(path string) error {
	if err := os.MkdirAll(path, 0o750); err != nil {
		return fmt.Errorf("make %s: %w", path, err)
	}
	return nil
}

// readOnly leaves the files and directories under dir readable by the
// operator only, whose agents read them, with no write bit, so a shell
// command cannot change the copy either.
func readOnly(dir string) error {
	var files, dirs []string
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.Type()&os.ModeSymlink != 0:
		case d.IsDir():
			dirs = append(dirs, p)
		default:
			files = append(files, p)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("make the copy read-only: %w", err)
	}
	for _, f := range files {
		if err := os.Chmod(f, 0o400); err != nil {
			return fmt.Errorf("make the copy read-only: %w", err)
		}
	}
	// Directories last and deepest first, so each is still writable while
	// what is inside it changes.
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := os.Chmod(dirs[i], 0o500); err != nil { //nolint:gosec // G302: a directory needs its x bit to be read into
			return fmt.Errorf("make the copy read-only: %w", err)
		}
	}
	return nil
}

// Brief tells an agent where each copy is and that it is only to read.
func Brief(cs []Checked) string {
	if len(cs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(`
Reference repos: afm made a read-only copy of each repo below, at the ref given, for you to read with your file
tools (Read, Grep, Glob). They are not part of your worktree: never edit, commit or push anything in them; afm
refuses any edit there.
`)
	for _, c := range cs {
		fmt.Fprintf(&b, "- %s at %s (commit %s): %s\n", c.Repo, c.Ref, c.Commit, c.Dir)
	}
	return b.String()
}

// AddDirs are the flags that let an agent's file tools read each copy.
func AddDirs(cs []Checked) []string {
	var out []string
	for _, c := range cs {
		out = append(out, "--add-dir", c.Dir)
	}
	return out
}

// git runs git in dir, never asking for a password, writing its output to
// out when set and returning it otherwise.
func git(ctx context.Context, dir string, out io.Writer, args ...string) ([]byte, error) {
	//nolint:gosec // G204: only git, with afm's own arguments and the pack's listed clone.
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if out != nil {
		cmd.Stdout = out
	}
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, errors.New(msg)
		}
		return nil, fmt.Errorf("git %s: %w", args[0], err)
	}
	return stdout.Bytes(), nil
}
