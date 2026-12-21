// Package pushcheck closes the shell gap in surface leases. The edit hook
// sees only the agent's edit tools, but a shell command can write a file
// too, so before a branch is published the conductor compares every file the
// push changes with the surface map and refuses a push touching a surface
// the ticket holds no lease on (docs/design.md, Shared surfaces).
package pushcheck

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// ErrUnleased means the branch changes files inside a surface its ticket
// holds no lease on.
var ErrUnleased = errors.New("branch touches a surface the ticket holds no lease on")

// Checker checks one run's branches against its surfaces and leases.
type Checker struct {
	st     *store.Store
	runID  int64
	base   string
	remote string
}

// New returns a checker comparing branches with base, such as origin/main.
// remote, such as origin, is where branches are pushed: a push is checked on
// what it changes since the branch's copy there. With no remote, or no copy
// there yet, the whole branch is checked.
func New(st *store.Store, runID int64, base, remote string) (*Checker, error) {
	if st == nil || runID <= 0 || base == "" {
		return nil, errors.New("pushcheck: a store, a run and a base are all required")
	}
	return &Checker{st: st, runID: runID, base: base, remote: remote}, nil
}

// Check returns an error wrapping ErrUnleased, naming each file and its
// surface, when pushing branch in the repo at dir changes a file inside a
// surface ticket was granted no lease on in this run. A lease released since
// still counts: builders release once their edits are in. It fails closed: a
// branch it cannot read is refused too.
func (c *Checker) Check(ctx context.Context, ticket, dir, branch string) error {
	files, err := c.pushedFiles(ctx, dir, branch)
	if err != nil {
		return fmt.Errorf("push check %s: %w", branch, err)
	}
	bad, err := hub.UnleasedFiles(ctx, c.st, c.runID, ticket, files)
	if err != nil {
		return fmt.Errorf("push check %s: %w", branch, err)
	}
	if len(bad) == 0 {
		return nil
	}
	parts := make([]string, len(bad))
	for i, v := range bad {
		parts[i] = fmt.Sprintf("%s (surface %s)", v.Path, v.Surface)
	}
	return fmt.Errorf("push check %s: %w: %s holds no lease covering %s; claim the surface or take the change out",
		branch, ErrUnleased, ticket, strings.Join(parts, ", "))
}

// PushSurfaces names the surfaces of ticket's repo that pushing branch
// changes files in, sorted, for a fix round to lease before its push
// . None means the push needs no lease.
func (c *Checker) PushSurfaces(ctx context.Context, ticket, dir, branch string) ([]string, error) {
	repo, err := c.st.TicketRepo(ctx, c.runID, ticket)
	if err != nil {
		return nil, fmt.Errorf("surfaces of the push of %s: %w", branch, err)
	}
	surfaces, err := c.st.ListSurfaces(ctx, c.runID)
	if err != nil {
		return nil, fmt.Errorf("surfaces of the push of %s: %w", branch, err)
	}
	files, err := c.pushedFiles(ctx, dir, branch)
	if err != nil {
		return nil, fmt.Errorf("surfaces of the push of %s: %w", branch, err)
	}
	var out []string
	for _, sf := range surfaces {
		if sf.Repo == repo && slices.ContainsFunc(files, func(f string) bool { return hub.InSurface(sf, f) }) {
			out = append(out, sf.Name)
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// UnleasedSurfaces names, sorted, the surfaces of ticket's repo that pushing
// branch changes files in and ticket was granted no lease on in the run: the
// ones Check would refuse the push for, for a publish to lease first
// . A DB-owned surface is left out, as only the DB agent grants
// its lease, with a migration id, so the push check still judges it.
func (c *Checker) UnleasedSurfaces(ctx context.Context, ticket, dir, branch string) ([]string, error) {
	touched, err := c.PushSurfaces(ctx, ticket, dir, branch)
	if err != nil || len(touched) == 0 {
		return nil, err
	}
	repo, err := c.st.TicketRepo(ctx, c.runID, ticket)
	if err != nil {
		return nil, fmt.Errorf("unleased surfaces of the push of %s: %w", branch, err)
	}
	surfaces, err := c.st.ListSurfaces(ctx, c.runID)
	if err != nil {
		return nil, fmt.Errorf("unleased surfaces of the push of %s: %w", branch, err)
	}
	leases, err := c.st.ListLeases(ctx, c.runID)
	if err != nil {
		return nil, fmt.Errorf("unleased surfaces of the push of %s: %w", branch, err)
	}
	return slices.DeleteFunc(touched, func(name string) bool {
		if slices.ContainsFunc(surfaces, func(sf store.Surface) bool {
			return sf.Repo == repo && sf.Name == name && sf.Owner == hub.RoleDB
		}) {
			return true
		}
		// Released counts, as it does for Check: the builder edited under it.
		return slices.ContainsFunc(leases, func(l store.Lease) bool {
			return l.Repo == repo && l.Surface == name && l.TicketKey == ticket &&
				(l.State == store.LeaseGranted || l.State == store.LeaseReleased)
		})
	}), nil
}

// pushedFiles lists the files pushing branch changes: those it changes since
// it left base, less any its copy on the remote already has as they are. A
// base merged in since is not the branch's change, and what an earlier push
// carried was checked then, or by the run that pushed it.
func (c *Checker) pushedFiles(ctx context.Context, dir, branch string) ([]string, error) {
	files, err := changedFiles(ctx, dir, c.base, "...", branch)
	if err != nil || c.remote == "" {
		return files, err
	}
	tip := c.remote + "/" + branch
	if !hasRef(ctx, dir, "refs/remotes/"+tip) {
		return files, nil
	}
	since, err := changedFiles(ctx, dir, tip, "..", branch)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(files, func(f string) bool { return !slices.Contains(since, f) }), nil
}

// hasRef reports whether the repo at dir has ref.
func hasRef(ctx context.Context, dir, ref string) bool {
	if strings.HasPrefix(ref, "-") {
		return false
	}
	//nolint:gosec // G204: git rev-parse of a ref checked just above.
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "--verify", "--quiet", ref)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	return cmd.Run() == nil
}

// changedFiles lists the files changed between from and to, joined by dots:
// "..." for what to changes since it left from, ".." for how the two
// differ. With renames off, a file moved out of a surface shows as deleted
// there, so moving it counts as touching the surface.
func changedFiles(ctx context.Context, dir, from, dots, to string) ([]string, error) {
	if strings.HasPrefix(from, "-") || strings.HasPrefix(to, "-") {
		return nil, fmt.Errorf("refusing option-like revision %q%s%q", from, dots, to)
	}
	//nolint:gosec // G204: git diff with revisions checked just above.
	cmd := exec.CommandContext(ctx, "git", "diff", "--name-only", "--no-renames", "-z", from+dots+to, "--")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("list changed files: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	var files []string
	for _, f := range strings.Split(string(out), "\x00") {
		if f != "" {
			files = append(files, f)
		}
	}
	return files, nil
}
