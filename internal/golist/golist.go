// Package golist answers what a Go test package in a clone reaches: the
// directories of every package its tests import, its own included, and the
// files those packages embed. afm uses it to tell a failing test the branch
// cannot have broken from one it can.
package golist

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Repo is a clone of a repo, which may hold several Go modules.
type Repo struct {
	Dir string
}

// Reach is what a test package reaches, relative to the clone in slash
// form: Dirs, the directories of the packages its tests import, its own
// included; Files, the files those packages embed. Packages outside the
// clone (the standard library, the module cache) are left out.
type Reach struct {
	Dirs  []string
	Files []string
}

// TestReach is what the tests of the package with import path pkg reach, as
// `go list -deps -test` sees them under every build tag its own files name.
// It fails when no module in the clone holds pkg or go list cannot list it.
func (r Repo) TestReach(ctx context.Context, pkg string) (Reach, error) {
	if pkg == "" {
		return Reach{}, errors.New("golist: no package named")
	}
	mods, err := modules(r.Dir)
	if err != nil {
		return Reach{}, err
	}
	m, ok := holder(mods, pkg)
	if !ok {
		return Reach{}, fmt.Errorf("golist: no module in %s holds %s", r.Dir, pkg)
	}
	dir := filepath.Join(m.dir, filepath.FromSlash(strings.TrimPrefix(strings.TrimPrefix(pkg, m.path), "/")))
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return Reach{}, fmt.Errorf("golist: %s has no directory %s", pkg, dir)
	}
	tags, err := dirTags(dir)
	if err != nil {
		return Reach{}, err
	}
	args := []string{"list", "-deps", "-test",
		"-f", "{{.Dir}}{{range .EmbedFiles}}|{{.}}{{end}}{{range .TestEmbedFiles}}|{{.}}{{end}}{{range .XTestEmbedFiles}}|{{.}}{{end}}"}
	if len(tags) > 0 {
		args = append(args, "-tags="+strings.Join(tags, ","))
	}
	args = append(args, "./"+filepath.ToSlash(mustRel(m.dir, dir)))
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = m.dir
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return Reach{}, fmt.Errorf("golist: go list %s: %w: %s", pkg, err, strings.TrimSpace(string(ee.Stderr)))
		}
		return Reach{}, fmt.Errorf("golist: go list %s: %w", pkg, err)
	}
	return r.reach(string(out))
}

// reach reads go list's lines, a directory then its embedded files, into a
// Reach of the parts inside the clone.
func (r Repo) reach(out string) (Reach, error) {
	root, err := filepath.Abs(r.Dir)
	if err != nil {
		return Reach{}, fmt.Errorf("golist: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	var re Reach
	for line := range strings.Lines(out) {
		parts := strings.Split(strings.TrimSpace(line), "|")
		dir, ok := inside(root, parts[0])
		if !ok {
			continue
		}
		if !slices.Contains(re.Dirs, dir) {
			re.Dirs = append(re.Dirs, dir)
		}
		for _, f := range parts[1:] {
			re.Files = append(re.Files, pathJoin(dir, f))
		}
	}
	slices.Sort(re.Dirs)
	slices.Sort(re.Files)
	return re, nil
}

// inside is dir relative to root in slash form, and whether it is in root.
func inside(root, dir string) (string, bool) {
	if dir == "" {
		return "", false
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

func pathJoin(dir, f string) string {
	if dir == "." {
		return f
	}
	return dir + "/" + f
}

func mustRel(base, target string) string {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return "."
	}
	return rel
}

// module is one go.mod in the clone: its module path and directory.
type module struct {
	path string
	dir  string
}

// skipped are folders that hold other people's code or none at all.
var skipped = map[string]bool{".git": true, "vendor": true, "node_modules": true, "testdata": true}

// modules are the Go modules in the clone at dir.
func modules(dir string) ([]module, error) {
	var out []module
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && p != dir && (skipped[d.Name()] || strings.HasPrefix(d.Name(), ".")) {
			return filepath.SkipDir
		}
		if d.IsDir() || d.Name() != "go.mod" {
			return nil
		}
		path, err := modulePath(p)
		if err != nil {
			return err
		}
		if path != "" {
			out = append(out, module{path: path, dir: filepath.Dir(p)})
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("golist: find the modules in %s: %w", dir, err)
	}
	return out, nil
}

// modulePath is the module path a go.mod declares, empty if none.
func modulePath(gomod string) (string, error) {
	f, err := os.Open(gomod) //nolint:gosec // G304: a go.mod in the repo's own clone
	if err != nil {
		return "", fmt.Errorf("read %s: %w", gomod, err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(sc.Text()), "module"); ok {
			return strings.Trim(strings.TrimSpace(rest), `"`), nil
		}
	}
	if err := sc.Err(); err != nil {
		return "", fmt.Errorf("read %s: %w", gomod, err)
	}
	return "", nil
}

// holder is the module whose path is the longest prefix of pkg.
func holder(mods []module, pkg string) (module, bool) {
	var best module
	for _, m := range mods {
		if (pkg == m.path || strings.HasPrefix(pkg, m.path+"/")) && len(m.path) > len(best.path) {
			best = m
		}
	}
	return best, best.path != ""
}

// dirTags are the build tags the Go files in dir name.
func dirTags(dir string) ([]string, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return nil, fmt.Errorf("golist: list %s: %w", dir, err)
	}
	var out []string
	for _, f := range files {
		src, err := os.ReadFile(f) //nolint:gosec // G304: a test file in the repo's own clone
		if err != nil {
			return nil, fmt.Errorf("golist: read %s: %w", f, err)
		}
		for _, t := range buildTags(string(src)) {
			if !slices.Contains(out, t) {
				out = append(out, t)
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

var tagWord = regexp.MustCompile(`!?[A-Za-z_][A-Za-z0-9_.]*`)

// buildTags are the tags a file's //go:build line asks for: those it names
// without a negation, leaving out Go versions. Setting a negated tag would
// leave files out, the opposite of what is wanted.
func buildTags(src string) []string {
	var out []string
	for line := range strings.Lines(src) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "package ") {
			break
		}
		expr, ok := strings.CutPrefix(line, "//go:build ")
		if !ok {
			continue
		}
		for _, w := range tagWord.FindAllString(expr, -1) {
			if strings.HasPrefix(w, "!") || strings.HasPrefix(w, "go1") || slices.Contains(out, w) {
				continue
			}
			out = append(out, w)
		}
	}
	slices.Sort(out)
	return out
}
