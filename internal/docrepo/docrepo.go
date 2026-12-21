// Package docrepo reads a document kept in a git repository as its
// upstream has it now. It fetches with the operator's own git and
// credentials, and reads the fetched commit, so the working copy is never
// checked out, merged or changed and nothing is ever pushed.
package docrepo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// fetchLimit is the longest one fetch may take, so a remote that hangs
// does not stop every later read.
const fetchLimit = 2 * time.Minute

// Check says whether path is a file in a git working copy whose branch has
// an upstream to fetch.
func Check(ctx context.Context, path string) error {
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	_, _, err := locate(ctx, path)
	return err
}

// Read fetches path's repository and returns path as its branch's upstream
// has it.
func Read(ctx context.Context, path string) ([]byte, error) {
	upstream, rel, err := locate(ctx, path)
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(path)
	fctx, cancel := context.WithTimeout(ctx, fetchLimit)
	defer cancel()
	if _, err := git(fctx, dir, "fetch", "--quiet", "--no-write-fetch-head"); err != nil {
		return nil, fmt.Errorf("fetch %s: %w", dir, err)
	}
	text, err := git(ctx, dir, "show", upstream+":"+rel)
	if err != nil {
		return nil, fmt.Errorf("read %s at %s: %w", rel, upstream, err)
	}
	return text, nil
}

// Root is the top folder of the working copy path is in.
func Root(ctx context.Context, path string) (string, error) {
	top, err := git(ctx, filepath.Dir(path), "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("%s is not in a git working copy: %w", path, err)
	}
	return strings.TrimSpace(string(top)), nil
}

// locate is the upstream of path's branch and path within its repository.
func locate(ctx context.Context, path string) (upstream, rel string, err error) {
	dir := filepath.Dir(path)
	prefix, err := git(ctx, dir, "rev-parse", "--show-prefix")
	if err != nil {
		return "", "", fmt.Errorf("%s is not in a git working copy: %w", path, err)
	}
	up, err := git(ctx, dir, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}")
	if err != nil {
		return "", "", fmt.Errorf("%s: its branch has no upstream to fetch: %w", dir, err)
	}
	return strings.TrimSpace(string(up)), strings.TrimSpace(string(prefix)) + filepath.Base(path), nil
}

// git runs git in dir, never asking for a password: a credential the
// operator's git cannot give unasked is a failed read, not a hung one.
func git(ctx context.Context, dir string, args ...string) ([]byte, error) {
	//nolint:gosec // G204: only git, with afm's own arguments and the operator's followed path.
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, errors.New(msg)
		}
		return nil, fmt.Errorf("git %s: %w", args[0], err)
	}
	return out, nil
}
