// Package disk guards free disk space on the host and inside Docker. A
// check that writes without end can fill Docker's virtual disk and the
// host's under it, and then Docker cannot even delete containers: every
// other ticket's stack fails with it. So afm starts no stack or check while
// either disk is low, and stops a running check that takes either under a
// hard floor.
package disk

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// GB is a gigabyte, as disk sizes are given.
const GB int64 = 1_000_000_000

// Defaults for limits left at zero.
const (
	DefaultHostMin   = 20 * GB // free on the host before a stack or check starts
	DefaultDockerMin = 20 * GB // free inside Docker before a stack or check starts
	DefaultFloor     = 5 * GB  // a running check that takes either disk under this is stopped
	DefaultEvery     = 30 * time.Second
)

// Space is free space on the host disk and inside Docker. Docker is false
// when Docker's was not read, as for a run with no stack.
type Space struct {
	HostFree   int64 `json:"host_free_bytes"`
	DockerFree int64 `json:"docker_free_bytes,omitempty"`
	Docker     bool  `json:"docker,omitempty"`
}

// Limits are the free space a new stack or check needs, and the floor a
// running check must not take either disk under.
type Limits struct {
	HostMin   int64
	DockerMin int64
	Floor     int64
}

// WithDefaults fills in limits left at zero.
func (l Limits) WithDefaults() Limits {
	l.HostMin = cmp.Or(l.HostMin, DefaultHostMin)
	l.DockerMin = cmp.Or(l.DockerMin, DefaultDockerMin)
	l.Floor = cmp.Or(l.Floor, DefaultFloor)
	return l
}

// Low says why s has no room for a new stack or check, or "" when it has.
func (l Limits) Low(s Space) string {
	l = l.WithDefaults()
	switch {
	case s.HostFree < l.HostMin:
		return fmt.Sprintf("low disk: %s free on the host, under %s", FormatGB(s.HostFree), FormatGB(l.HostMin))
	case s.Docker && s.DockerFree < l.DockerMin:
		return fmt.Sprintf("low disk: %s free in Docker, under %s", FormatGB(s.DockerFree), FormatGB(l.DockerMin))
	}
	return ""
}

// Against is s's free space on each disk set against its limit, for a
// person deciding whether to clear space. A Docker that was not read is
// said to be so, never low.
func (l Limits) Against(s Space) string {
	l = l.WithDefaults()
	side := func(free, limit int64, where string) string {
		rel := "over"
		if free < limit {
			rel = "under"
		}
		return fmt.Sprintf("%s free %s, %s the %s limit", FormatGB(free), where, rel, FormatGB(limit))
	}
	docker := "Docker not read"
	if s.Docker {
		docker = side(s.DockerFree, l.DockerMin, "in Docker")
	}
	return "Disk: " + side(s.HostFree, l.HostMin, "on the host") + "; " + docker
}

// UnderFloor reports whether either disk is under the floor.
func (l Limits) UnderFloor(s Space) bool {
	l = l.WithDefaults()
	return s.HostFree < l.Floor || (s.Docker && s.DockerFree < l.Floor)
}

// FormatGB is a size in GB, with a decimal under 10 GB, where one matters.
func FormatGB(b int64) string {
	gb := float64(b) / float64(GB)
	if gb < 10 {
		return fmt.Sprintf("%.1f GB", gb)
	}
	return fmt.Sprintf("%.0f GB", gb)
}

// Reader reads free space on the host filesystem holding Path and, with
// Docker, inside Docker: df in a throwaway container sees the disk Docker
// keeps images, containers and volumes on, which on a Mac is a virtual
// disk the host's own filesystem says nothing of.
type Reader struct {
	Path   string
	Docker bool
	Log    *slog.Logger
	run    func(ctx context.Context, name string, args ...string) (string, error)
}

// ProbeImage is the image Docker's free space is read in: small, and with df.
const ProbeImage = "busybox"

// Read reads both disks. A Docker that cannot be read leaves Docker unread,
// logged, rather than failing: the host's reading still guards.
func (r Reader) Read(ctx context.Context) (Space, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(r.Path, &st); err != nil {
		return Space{}, fmt.Errorf("read free space on %s: %w", r.Path, err)
	}
	s := Space{HostFree: int64(st.Bavail) * int64(st.Bsize)} //nolint:gosec,unconvert // block counts fit; Bsize's type differs by OS
	if !r.Docker {
		return s, nil
	}
	run := r.run
	if run == nil {
		run = runCommand
	}
	out, err := run(ctx, "docker", "run", "--rm", "--network", "none", ProbeImage, "df", "-Pk", "/")
	if err == nil {
		s.DockerFree, err = parseDF(out)
	}
	if err != nil {
		if r.Log != nil {
			r.Log.Warn("read Docker's free disk space", "err", err)
		}
		return s, nil
	}
	s.Docker = true
	return s, nil
}

func runCommand(ctx context.Context, name string, args ...string) (string, error) {
	//nolint:gosec // G204: docker with afm's own arguments.
	out, err := exec.CommandContext(ctx, name, args...).Output()
	if err != nil {
		return "", fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return string(out), nil
}

// parseDF reads the available KiB from df -Pk's one filesystem line.
func parseDF(out string) (int64, error) {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	f := strings.Fields(lines[len(lines)-1])
	if len(lines) < 2 || len(f) < 4 {
		return 0, fmt.Errorf("df output %q has no filesystem line", strings.TrimSpace(out))
	}
	kib, err := strconv.ParseInt(f[3], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("df available %q is not a number: %w", f[3], err)
	}
	return kib << 10, nil
}

// Guard holds stacks and checks to Limits. Readings are shared for Every
// (default DefaultEvery), the resource samples' interval, so the run's
// sampler and every running check read the disks once between them. Note,
// when set, hears that a ticket's check waits for room, and with an empty
// reason that it started. A nil Guard checks nothing.
type Guard struct {
	Read   func(ctx context.Context) (Space, error)
	Limits Limits
	Every  time.Duration
	Note   func(ctx context.Context, key, reason string)

	mu   sync.Mutex
	last Space
	at   time.Time
}

func (g *Guard) every() time.Duration { return cmp.Or(g.Every, DefaultEvery) }

// Space is the latest reading, read again once it is older than Every.
func (g *Guard) Space(ctx context.Context) (Space, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.at.IsZero() && time.Since(g.at) < g.every() {
		return g.last, nil
	}
	return g.readLocked(ctx)
}

// Fresh reads the disks now, as after a stack is removed.
func (g *Guard) Fresh(ctx context.Context) (Space, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.readLocked(ctx)
}

func (g *Guard) readLocked(ctx context.Context) (Space, error) {
	s, err := g.Read(ctx)
	if err != nil {
		return Space{}, err
	}
	g.last, g.at = s, time.Now()
	return s, nil
}

// Low says why there is no room for a new stack or check now, or "" when
// there is. A host whose free space cannot be read has no room: nothing
// starts on a disk afm cannot see.
func (g *Guard) Low(ctx context.Context) string {
	if g == nil {
		return ""
	}
	s, err := g.Space(ctx)
	if err != nil {
		return "could not read free disk space: " + err.Error()
	}
	return g.Limits.Low(s)
}

// Wait returns once there is room for the ticket's check, noting each new
// reason it waits for, and that it started when it waited at all. It
// returns ctx's error when ctx ends first.
func (g *Guard) Wait(ctx context.Context, key string) error {
	if g == nil {
		return nil
	}
	noted := ""
	for {
		why := g.Low(ctx)
		if why == "" {
			if noted != "" {
				g.note(ctx, key, "")
			}
			return nil
		}
		if why != noted {
			g.note(ctx, key, why)
			noted = why
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for disk space: %s: %w", why, ctx.Err())
		case <-time.After(g.every()):
		}
	}
}

func (g *Guard) note(ctx context.Context, key, reason string) {
	if g.Note != nil {
		g.Note(context.WithoutCancel(ctx), key, reason)
	}
}

// Watch reads the disks every Every while a check runs, and calls stop
// once with the reading that took either disk under the floor. The func it
// returns ends the watch and waits for it.
func (g *Guard) Watch(ctx context.Context, stop func(Space)) func() {
	if g == nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() {
		t := time.NewTicker(g.every())
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			if s, err := g.Space(ctx); err == nil && g.Limits.UnderFloor(s) {
				stop(s)
				return
			}
		}
	})
	return func() {
		cancel()
		wg.Wait()
	}
}
