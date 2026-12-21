// Package gatenotes keeps what a pack's review gate skill is given beside a
// ticket's branch: a notes folder it keeps between its rounds, and the list
// of checks afm already ran and passed. Both live in afm's own folder, kept
// per repo, never in a working tree, so they never reach a pull request,
// and they outlive the ticket's worktree being torn down and made again, as
// on a restart.
package gatenotes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// BaseEnv names the folder the gate folders live in, when set. It is read
// by afm serve and by the hook process Claude Code starts, which inherits
// it, so both find the same folder.
const BaseEnv = "AFM_GATE_DIR"

// Root is the ticket's gate folder: <base>/<repo>-<hash>/<key>, where base
// is $AFM_GATE_DIR or ~/.afm/gate, and the hash is of the repo's common git
// directory, so every worktree of a repo shares it and two repos with one
// name do not. It is not under the git directory: Claude Code refuses an
// agent's writes inside any .git folder, whatever its allow rules or a
// hook's allow say.
func Root(ctx context.Context, worktree, key string) (string, error) {
	common, err := commonDir(ctx, worktree, key)
	if err != nil {
		return "", err
	}
	base := os.Getenv(BaseEnv)
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("gate notes %s: %w", key, err)
		}
		base = filepath.Join(home, ".afm", "gate")
	}
	if resolved, err := filepath.EvalSymlinks(common); err == nil {
		common = resolved
	}
	sum := sha256.Sum256([]byte(common))
	repo := filepath.Base(filepath.Dir(common)) + "-" + hex.EncodeToString(sum[:])[:12]
	return filepath.Join(base, repo, strings.ToLower(key)), nil
}

// commonDir is the repo's common git directory, shared by its worktrees.
func commonDir(ctx context.Context, worktree, key string) (string, error) {
	//nolint:gosec // G204: git with a fixed subcommand, in afm's own worktree.
	out, err := exec.CommandContext(ctx, "git", "-C", worktree, "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	if err != nil {
		return "", fmt.Errorf("gate notes %s: find the git directory: %w", key, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// Notes is the ticket's notes folder, made if it is not there yet.
func Notes(ctx context.Context, worktree, key string) (string, error) {
	root, err := Root(ctx, worktree, key)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(root, "notes")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("gate notes %s: %w", key, err)
	}
	return dir, nil
}

// Remove deletes the ticket's gate folder, once the ticket leaves the run.
// A folder that is not there is not an error. The folder an older afm kept
// under the git directory goes too.
func Remove(ctx context.Context, repo, key string) error {
	root, err := Root(ctx, repo, key)
	if err != nil {
		return err
	}
	common, err := commonDir(ctx, repo, key)
	if err != nil {
		return err
	}
	for _, dir := range []string{root, filepath.Join(common, "afm", "gate", strings.ToLower(key))} {
		if err := os.RemoveAll(dir); err != nil {
			return fmt.Errorf("gate notes %s: remove: %w", key, err)
		}
	}
	return nil
}

// Inside reports whether path is a file inside dir, after cleaning, so a
// path climbing out with .. is not.
func Inside(path, dir string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(path))
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Ran is one check's last result: on which commit and whether it passed.
type Ran struct {
	Name    string
	Command string
	Commit  string
	Passed  bool
}

// Check is a check as the ran-checks file lists it.
type Check struct {
	Name    string `json:"name"`
	Command string `json:"command"`
}

// RanFile is the ran-checks file: the commit, the result and the checks
// that passed on it.
type RanFile struct {
	Commit string  `json:"commit"`
	Result string  `json:"result"`
	Checks []Check `json:"checks"`
}

// WriteRan writes the ticket's ran-checks file for commit, listing only
// the checks that passed on it, and returns its path.
func WriteRan(ctx context.Context, worktree, key, commit string, ran []Ran) (string, error) {
	if commit == "" {
		return "", errors.New("gate notes " + key + ": no commit to list checks for")
	}
	root, err := Root(ctx, worktree, key)
	if err != nil {
		return "", err
	}
	f := RanFile{Commit: commit, Result: "passed", Checks: []Check{}}
	for _, r := range ran {
		if r.Passed && r.Commit == commit {
			f.Checks = append(f.Checks, Check{Name: r.Name, Command: r.Command})
		}
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return "", fmt.Errorf("gate notes %s: %w", key, err)
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", fmt.Errorf("gate notes %s: %w", key, err)
	}
	path := filepath.Join(root, "ran-checks.json")
	if err := os.WriteFile(path, append(b, '\n'), 0o600); err != nil {
		return "", fmt.Errorf("gate notes %s: %w", key, err)
	}
	return path, nil
}
