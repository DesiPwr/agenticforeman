package sandbox

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Reclaim removes the volumes and worktrees of stalled tickets whose newest
// recovery ref is older than keep, and returns their keys. Recovery refs and
// branches are kept, so the work can still be recovered. Tickets in building
// are skipped, since a stalled ticket can be picked up again; so are tickets
// already reclaimed.
func (m *Manager) Reclaim(ctx context.Context, keep time.Duration, building map[string]bool) ([]string, error) {
	due, err := m.due(ctx, keep, building)
	if err != nil {
		return nil, err
	}
	var done []string
	for _, sb := range due {
		if err := m.reclaimStalled(ctx, sb); err != nil {
			return done, err
		}
		done = append(done, sb.Key)
	}
	return done, nil
}

// reclaimStalled removes every stack the ticket has, from this run or an
// earlier one (each run names its projects after itself), then its worktree.
func (m *Manager) reclaimStalled(ctx context.Context, sb Sandbox) error {
	for _, project := range m.projectsOf(sb.Key) {
		if err := m.removeProject(ctx, sb, project); err != nil {
			return err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.removeWorktree(ctx, sb)
}

// projectsOf names the ticket's Compose projects afm still has a config for,
// whichever run made them.
func (m *Manager) projectsOf(key string) []string {
	files, _ := filepath.Glob(m.composeFile("*-" + strings.ToLower(key))) // only a bad pattern errors
	projects := make([]string, len(files))
	for i, f := range files {
		projects[i] = strings.TrimSuffix(filepath.Base(f), ".json")
	}
	return projects
}

// Reclaimable returns the keys Reclaim would remove now, and removes nothing.
func (m *Manager) Reclaimable(ctx context.Context, keep time.Duration, building map[string]bool) ([]string, error) {
	due, err := m.due(ctx, keep, building)
	if err != nil {
		return nil, err
	}
	keys := make([]string, len(due))
	for i, sb := range due {
		keys[i] = sb.Key
	}
	return keys, nil
}

// due returns the sandboxes past their keep period, by key.
func (m *Manager) due(ctx context.Context, keep time.Duration, building map[string]bool) ([]Sandbox, error) {
	newest, err := m.recoveryTimes(ctx)
	if err != nil {
		return nil, err
	}
	cutoff := m.now().Add(-keep).Unix()
	var due []Sandbox
	for _, key := range slices.Sorted(maps.Keys(newest)) {
		sb := Sandbox{Key: key, Dir: filepath.Join(m.cfg.Root, strings.ToLower(key)), Project: m.project(key)}
		if newest[key] > cutoff || building[key] || !m.hasLeftovers(sb) {
			continue
		}
		due = append(due, sb)
	}
	return due, nil
}

// recoveryTimes reads every ticket's newest recovery ref time, by key.
func (m *Manager) recoveryTimes(ctx context.Context) (map[string]int64, error) {
	out, err := m.git(ctx, "for-each-ref", "--format=%(refname)", recoveryPrefix)
	if err != nil {
		return nil, fmt.Errorf("sandbox: list recovery refs: %w", err)
	}
	newest := map[string]int64{}
	for _, ref := range strings.Fields(out) {
		key, stamp, ok := strings.Cut(strings.TrimPrefix(ref, recoveryPrefix), "/")
		key = strings.ToUpper(key)
		ts, err := strconv.ParseInt(stamp, 10, 64)
		if !ok || err != nil || !keyPattern.MatchString(key) {
			continue
		}
		if ts > newest[key] {
			newest[key] = ts
		}
	}
	return newest, nil
}

func (m *Manager) hasLeftovers(sb Sandbox) bool {
	return exists(sb.Dir) || len(m.projectsOf(sb.Key)) > 0
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
