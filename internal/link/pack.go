package link

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
)

// Pack is a worker's own clone of the pack. It fetches with its owner's
// own git access and renders with its owner's own environment, so the
// keys a rendered pack holds are the owner's and never leave the machine.
// Render is a command run in Dir after an update, such as bin/render-pack
// (relative to Dir unless absolute); empty renders nothing. Version is
// the version of a pack with no Dir, for a worker whose pack is not a
// clone.
type Pack struct {
	Dir     string
	Render  string
	Version string
}

// Current is the version of the worker's pack.
func (p *Pack) Current(ctx context.Context) string {
	if p == nil {
		return ""
	}
	if p.Dir == "" {
		return p.Version
	}
	return PackVersion(ctx, p.Dir)
}

// Sync brings the pack to version: it fetches, moves forward to version
// (never back, and never over the owner's own commits), and renders.
func (p *Pack) Sync(ctx context.Context, version string) error {
	if p == nil || p.Dir == "" {
		return fmt.Errorf("this machine's pack is not a git clone, so its owner updates it to %s by hand", version)
	}
	if err := gitRun(ctx, p.Dir, "fetch", "--quiet", "origin"); err != nil {
		return fmt.Errorf("fetch the pack: %w", err)
	}
	if err := gitRun(ctx, p.Dir, "cat-file", "-e", version+"^{commit}"); err != nil {
		return fmt.Errorf("the pack's remote has no commit %s", version)
	}
	if err := gitRun(ctx, p.Dir, "merge", "--quiet", "--ff-only", version); err != nil {
		return fmt.Errorf("move the pack forward to %s: %w", version, err)
	}
	return p.render(ctx)
}

func (p *Pack) render(ctx context.Context) error {
	if strings.TrimSpace(p.Render) == "" {
		return nil
	}
	bin := p.Render
	if !filepath.IsAbs(bin) {
		bin = filepath.Join(p.Dir, bin)
	}
	cmd := exec.CommandContext(ctx, bin) //nolint:gosec // G204: the owner's own render command
	cmd.Dir = p.Dir
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("render the pack with %s: %w: %s", p.Render, err, strings.TrimSpace(string(out)))
	}
	return nil
}
