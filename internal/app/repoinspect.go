package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// shortGitHub is owner/name, which names a GitHub repository.
var shortGitHub = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9._-]+$`)

// composeFiles are the Compose files a repo's root may hold, in the order
// docker compose looks for them.
var composeFiles = []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"}

// InspectRepo reads a repository for a new project: it clones
// the address where afm keeps clones, once, and reads its default branch,
// the checks its Makefile offers, its one-test command and its Compose
// files, for the operator to confirm. It never runs the repo's code.
func (b *backend) InspectRepo(ctx context.Context, address string) (api.RepoInspection, error) {
	address = strings.TrimSpace(address)
	if address == "" {
		return api.RepoInspection{}, &api.FieldError{Field: "address", Reason: "a repository address is required"}
	}
	gh := githubName(address)
	clone, err := cloneDir(b.clonesDir(), gh)
	if err != nil {
		return api.RepoInspection{}, &api.FieldError{Field: "address", Reason: err.Error()}
	}
	name := gh[strings.LastIndex(gh, "/")+1:]
	out := api.RepoInspection{Address: address, Name: name, GitHubRepo: gh, Clone: clone}
	if err := cloneOnce(ctx, cloneURL(address), out.Clone); err != nil {
		return api.RepoInspection{}, &api.FieldError{Field: "address", Reason: err.Error()}
	}
	base, err := defaultBranch(ctx, out.Clone)
	if err != nil {
		return api.RepoInspection{}, err
	}
	out.Base = base
	if err := readTestSetup(&out); err != nil {
		return api.RepoInspection{}, err
	}
	if r, ok := b.cfg.Pack.Recipe(gh); ok {
		out.Recipe = r.Name
	}
	return out, nil
}

// readTestSetup fills the checks the clone's Makefile offers, its Go
// one-test command and its Compose files, noting what is missing.
func readTestSetup(out *api.RepoInspection) error {
	have, err := makeTargets(out.Clone)
	if err != nil {
		return err
	}
	for _, t := range makeDefaults {
		if have[t] {
			out.Checks = append(out.Checks, "make "+t)
		}
	}
	if len(out.Checks) == 0 {
		out.Notes = append(out.Notes, "Its Makefile has no lint or test target: give the checks afm runs before a pull request.")
	}
	if exists(filepath.Join(out.Clone, "go.mod")) {
		out.TestCommand = "go test -run {test} {package}"
	}
	for _, f := range composeFiles {
		if exists(filepath.Join(out.Clone, f)) {
			out.Compose = append(out.Compose, f)
			break
		}
	}
	return nil
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// clonesDir is where repos added by address are cloned: Clones when set,
// else repos beside the store.
func (b *backend) clonesDir() string {
	if b.cfg.Clones != "" {
		return b.cfg.Clones
	}
	return filepath.Join(filepath.Dir(b.cfg.StorePath), "repos")
}

// githubName is owner/name as an address names it: the last two parts of
// its path, without .git, whatever its form (https, scp-style or a path).
func githubName(address string) string {
	a := strings.TrimSuffix(strings.TrimSuffix(address, "/"), ".git")
	a = strings.ReplaceAll(a, ":", "/")
	parts := strings.Split(a, "/")
	if len(parts) < 2 {
		return a
	}
	return parts[len(parts)-2] + "/" + parts[len(parts)-1]
}

// repoPart is one part of owner/name as GitHub allows it; "." and ".."
// are refused apart, as they name no repository.
var repoPart = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// cloneDir is where gh, owner/name, is cloned under clones. A name that is
// not two plain parts, or that would land outside clones, is refused, so
// no address can point afm's clone, or its clean-up, at other files.
func cloneDir(clones, gh string) (string, error) {
	owner, name, ok := strings.Cut(gh, "/")
	for _, p := range []string{owner, name} {
		if !ok || !repoPart.MatchString(p) || p == "." || p == ".." {
			return "", fmt.Errorf("%q does not name a repository as owner/name", gh)
		}
	}
	dir := filepath.Join(clones, owner, name)
	if rel, err := filepath.Rel(clones, dir); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%q would be cloned outside %s", gh, clones)
	}
	return dir, nil
}

// cloneURL is what git clones for an address: owner/name is GitHub's, unless
// a directory of that name is here; anything else is git's to read.
func cloneURL(address string) string {
	if shortGitHub.MatchString(address) && !exists(address) {
		return "https://github.com/" + address + ".git"
	}
	return address
}

// cloneOnce clones url into dir, unless dir is a clone already. A clone
// that fails is removed only when dir is the one it made: a directory that
// was there before is someone's, and is left as it was.
func cloneOnce(ctx context.Context, url, dir string) error {
	if exists(filepath.Join(dir, ".git")) {
		return nil
	}
	if exists(dir) {
		return fmt.Errorf("%s is there already and is no clone; move it away, then read the repo again", dir)
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o750); err != nil {
		return fmt.Errorf("make %s: %w", filepath.Dir(dir), err)
	}
	//nolint:gosec // G204: git with the operator's own address, after --.
	cmd := exec.CommandContext(ctx, "git", "clone", "--quiet", "--", url, dir)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		_ = os.RemoveAll(dir)
		return fmt.Errorf("git clone %s: %s", url, lastLine(string(out)))
	}
	return nil
}

// defaultBranch is the branch the clone's origin points HEAD at.
func defaultBranch(ctx context.Context, dir string) (string, error) {
	//nolint:gosec // G204: git in the clone afm made, with fixed arguments.
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "symbolic-ref", "--short", "refs/remotes/origin/HEAD").Output()
	if err == nil {
		return strings.TrimPrefix(strings.TrimSpace(string(out)), "origin/"), nil
	}
	//nolint:gosec // G204: git in the clone afm made, with fixed arguments.
	out, err = exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--abbrev-ref", "HEAD").Output()
	if err != nil {
		return "", fmt.Errorf("read the default branch of %s: %w", dir, err)
	}
	return strings.TrimSpace(string(out)), nil
}
