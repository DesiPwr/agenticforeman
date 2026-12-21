package release

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// ErrCINotPassed means the newest tag's commit has no finished, all-green CI
// run, so it is not installed.
var ErrCINotPassed = errors.New("CI has not passed for the newest tag")

// ErrRepoUnreadable means GitHub refused the login gh used to read afm's
// repo: it does not exist for that login, or the login may not read it.
var ErrRepoUnreadable = errors.New("this GitHub login cannot read the repository")

// UpdaterConfig names the operator's clone and remote (where tags are fetched
// from), the GitHub repository (where CI is checked), and the absolute path
// the afm binary is installed to.
type UpdaterConfig struct {
	Repo        string
	Remote      string
	GitHubRepo  string
	InstallPath string
	GHBin       string        // default "gh"
	Env         []string      // default the process's own
	GHTimeout   time.Duration // longest a gh call may take; default ghTimeout
	Web         WebBuilder    // builds the web UI; default NPM
	NoUI        bool          // install without the web UI, skipping its build
	// GHUser is a gh account signed in on this machine whose token reads
	// afm's repo, its tags and CI runs, and nothing else. Empty reads them
	// with the machine's own login. A worker sets it when that login is a
	// company's, which cannot read afm's repo.
	GHUser string
}

// ghTimeout bounds each gh call, so one that hangs fails the update.
const ghTimeout = time.Minute

// Updater installs the newest passing release.
type Updater struct {
	cfg UpdaterConfig
}

// Outcome is what Update did. To is the newest release; Installed says
// whether it was built and installed at Path.
type Outcome struct {
	From      string
	To        string
	Path      string
	Installed bool
	UI        bool
}

// NewUpdater checks cfg.
func NewUpdater(cfg UpdaterConfig) (*Updater, error) {
	switch {
	case cfg.Repo == "" || cfg.Remote == "" || cfg.GitHubRepo == "":
		return nil, errors.New("release: repo, remote and GitHub repository are required")
	case !filepath.IsAbs(cfg.InstallPath):
		return nil, fmt.Errorf("release: install path %q must be absolute", cfg.InstallPath)
	}
	// Absolute, because the build clones from inside a temporary directory,
	// where "." would mean that directory.
	repo, err := filepath.Abs(cfg.Repo)
	if err != nil {
		return nil, fmt.Errorf("release: repo %s: %w", cfg.Repo, err)
	}
	cfg.Repo = repo
	if cfg.GHBin == "" {
		cfg.GHBin = "gh"
	}
	if cfg.Env == nil {
		cfg.Env = os.Environ()
	}
	if cfg.GHTimeout <= 0 {
		cfg.GHTimeout = ghTimeout
	}
	if cfg.Web == nil {
		cfg.Web = NPM{Env: cfg.Env}
	}
	return &Updater{cfg: cfg}, nil
}

// Update installs the newest release tag if it is newer than current and its
// CI passed. It builds from a temporary worktree checked out at the tag, so
// the binary is stamped with the tag and the operator's checkout is untouched.
func (u *Updater) Update(ctx context.Context, current string) (Outcome, error) {
	return u.UpdateTo(ctx, current, "")
}

// UpdateTo installs tag, or with "" the newest release tag, as Update does:
// only when it is newer than current and its CI passed.
func (u *Updater) UpdateTo(ctx context.Context, current, tag string) (Outcome, error) {
	out := Outcome{From: current, Path: u.cfg.InstallPath}
	token, err := u.ghToken(ctx)
	if err != nil {
		return out, err
	}
	read := u.readEnv(token)
	if _, err := u.gitIn(ctx, read, u.cfg.Repo, "fetch", "--quiet", "--tags", u.cfg.Remote); err != nil {
		return out, fmt.Errorf("fetch tags: %w", err)
	}
	list, err := u.git(ctx, u.cfg.Repo, "tag", "--list", "v*")
	if err != nil {
		return out, fmt.Errorf("list tags: %w", err)
	}
	tags := strings.Fields(list)
	latest, ok := Latest(tags)
	if !ok {
		return out, errors.New("no release tags (vX.Y.Z) on the remote")
	}
	if tag != "" {
		if !IsRelease(tag) || !slices.Contains(tags, tag) {
			return out, fmt.Errorf("no tag %s on the remote", tag)
		}
		latest = tag
	}
	out.To = latest
	if !Newer(latest, current) {
		return out, nil
	}
	// Checked before CI and the build, so a missing Node stops the update
	// before it has done anything.
	if !u.cfg.NoUI {
		if err := u.cfg.Web.Ready(); err != nil {
			return out, fmt.Errorf("%w; install Node.js (it includes npm), or run afm self-update --no-ui to install afm without the web UI", err)
		}
	}
	commit, err := u.git(ctx, u.cfg.Repo, "rev-list", "-n", "1", latest)
	if err != nil {
		return out, fmt.Errorf("resolve %s: %w", latest, err)
	}
	if err := u.ciPassed(ctx, read, commit); err != nil {
		return out, fmt.Errorf("%s (%s): %w", latest, commit[:12], err)
	}
	if err := u.install(ctx, latest); err != nil {
		return out, err
	}
	out.Installed, out.UI = true, !u.cfg.NoUI
	return out, nil
}

// ciPassed requires at least one CI run on commit, every one finished and
// successful, read by gh run with env.
func (u *Updater) ciPassed(ctx context.Context, env []string, commit string) error {
	raw, err := u.gh(ctx, env, "run", "list", "--repo", u.cfg.GitHubRepo,
		"--commit", commit, "--json", "status,conclusion,workflowName")
	if err != nil {
		return fmt.Errorf("read CI runs: %w", err)
	}
	var runs []struct {
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
	}
	if err := json.Unmarshal(raw, &runs); err != nil {
		return fmt.Errorf("read CI runs: %w", err)
	}
	if len(runs) == 0 {
		return fmt.Errorf("no runs: %w", ErrCINotPassed)
	}
	for _, r := range runs {
		if r.Status != "completed" || r.Conclusion != "success" {
			return fmt.Errorf("a run is %s/%s: %w", r.Status, r.Conclusion, ErrCINotPassed)
		}
	}
	return nil
}

// install builds the tag in a throwaway local clone, checks the binary
// reports the tag, then moves it into place in one step. A clone, not a
// worktree: go build does not stamp a version in a linked worktree, whose
// .git is a file.
func (u *Updater) install(ctx context.Context, tag string) error {
	tmp, err := os.MkdirTemp("", "afm-release-")
	if err != nil {
		return fmt.Errorf("build %s: %w", tag, err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	src := filepath.Join(tmp, "src")
	if _, err := u.git(ctx, tmp, "-c", "advice.detachedHead=false", "clone", "--quiet", "--branch", tag, u.cfg.Repo, src); err != nil {
		return fmt.Errorf("check out %s: %w", tag, err)
	}
	ui := !u.cfg.NoUI
	if ui {
		if err := u.buildWeb(ctx, src); err != nil {
			return fmt.Errorf("build %s: %w", tag, err)
		}
	}

	built := filepath.Join(tmp, "afm")
	//nolint:gosec // G204: go build of afm's own command.
	build := exec.CommandContext(ctx, "go", "build", "-o", built, "./cmd/afm")
	build.Dir = src
	build.Env = u.cfg.Env
	if out, err := build.CombinedOutput(); err != nil {
		return fmt.Errorf("build %s: %w: %s", tag, err, strings.TrimSpace(string(out)))
	}
	if err := checkVersion(ctx, built, tag, ui); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(u.cfg.InstallPath), 0o750); err != nil {
		return fmt.Errorf("install %s: %w", tag, err)
	}
	staged := u.cfg.InstallPath + ".new"
	if err := copyFile(built, staged); err != nil {
		return fmt.Errorf("install %s: %w", tag, err)
	}
	if err := os.Rename(staged, u.cfg.InstallPath); err != nil {
		return fmt.Errorf("install %s: %w", tag, err)
	}
	return nil
}

// buildWeb runs the web build in the clone and checks it left an index.html
// for go build to embed: without one the binary would serve the UI-missing
// page.
func (u *Updater) buildWeb(ctx context.Context, src string) error {
	if err := u.cfg.Web.Build(ctx, src); err != nil {
		return fmt.Errorf("web UI: %w", err)
	}
	index := filepath.Join(src, "internal", "webui", "dist", "index.html")
	info, err := os.Stat(index)
	switch {
	case err != nil:
		return fmt.Errorf("web UI: the build made no internal/webui/dist/index.html: %w", err)
	case info.Size() == 0:
		return errors.New("web UI: the build made an empty internal/webui/dist/index.html")
	}
	return nil
}

// checkVersion refuses a binary that does not report the tag, which would
// mean it was not built from a clean checkout of it, or that does not carry
// the UI when it was built with one.
func checkVersion(ctx context.Context, bin, tag string, ui bool) error {
	//nolint:gosec // G204: the binary just built.
	out, err := exec.CommandContext(ctx, bin, "version").CombinedOutput()
	if err != nil {
		return fmt.Errorf("run the %s build: %w", tag, err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if lines[0] != "afm "+tag {
		return fmt.Errorf("the %s build reports %q, not afm %s", tag, lines[0], tag)
	}
	if ui && !slices.Contains(lines[1:], UIBuiltIn) {
		return fmt.Errorf("the %s build does not carry the web UI: it reports %q", tag, strings.Join(lines[1:], "; "))
	}
	return nil
}

// copyFile copies src to dst as an executable, beside the install path so the
// final rename stays on one filesystem.
func copyFile(src, dst string) error {
	b, err := os.ReadFile(src) //nolint:gosec // G304: the binary just built.
	if err != nil {
		return fmt.Errorf("read build: %w", err)
	}
	if err := os.WriteFile(dst, b, 0o755); err != nil { //nolint:gosec // G306: an executable is meant to be run
		return fmt.Errorf("write build: %w", err)
	}
	return nil
}

func (u *Updater) git(ctx context.Context, dir string, args ...string) (string, error) {
	return u.gitIn(ctx, u.cfg.Env, dir, args...)
}

// gitIn runs git in dir with env.
func (u *Updater) gitIn(ctx context.Context, env []string, dir string, args ...string) (string, error) {
	//nolint:gosec // G204: git with afm's own arguments.
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(append([]string(nil), env...), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}
