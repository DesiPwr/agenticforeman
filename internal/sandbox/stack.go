package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// WorktreeVar is set to the ticket's worktree while its Compose files are
// read, so files kept outside the repo, in a pack, can build and mount it.
const WorktreeVar = "AFM_WORKTREE"

// Stack is a repo's Docker Compose recipe. Each ticket runs its own copy as
// the Compose project "<run>-<ticket>".
type Stack struct {
	// Files are Compose files, relative to the worktree or absolute, as a
	// pack's are; empty means Compose's own default.
	Files        []string
	SetupService string        // service whose image runs Setup; empty means no setup
	Setup        []string      // setup command, such as migrations, run inside the project's network
	WaitTimeout  time.Duration // longest the health check waits; zero means five minutes
	// Runner, when set, puts every service in one network namespace with a
	// check runner, for checks that run inside the stack. TestCommand is
	// the one-test template agents run there through the hub, for at most
	// CheckTimeout.
	Runner       *Runner
	TestCommand  string
	CheckTimeout time.Duration
	// SetupChecks are in-stack commands that prepare the stack, such as
	// setup, migrate or seed, run in the runner each time the stack comes
	// up and before it is recorded healthy, so nothing else runs in a new
	// stack before them.
	SetupChecks []string
}

// Docker runs the docker CLI. CLI is the real one.
type Docker interface {
	Run(ctx context.Context, dir string, args ...string) (string, error)
}

// envDocker is a Docker that can add variables to a command's environment,
// as the docker CLI can. Compose reads them when it resolves its files.
type envDocker interface {
	RunEnv(ctx context.Context, dir string, env []string, args ...string) (string, error)
}

// runEnv runs args on d with env added, or without it when d cannot add
// any, as a stand-in for docker may not.
func runEnv(ctx context.Context, d Docker, dir string, env []string, args ...string) (string, error) {
	if e, ok := d.(envDocker); ok {
		return e.RunEnv(ctx, dir, env, args...) //nolint:wrapcheck // RunEnv names the command
	}
	return d.Run(ctx, dir, args...) //nolint:wrapcheck // Run names the command
}

// CLI is the docker command line.
func CLI() Docker { return execDocker{} }

type execDocker struct{}

// Run keeps stderr out of the output, which is often JSON, and in the error.
// A command that fails still returns what it printed, which for an in-stack
// check is the check's own output.
func (d execDocker) Run(ctx context.Context, dir string, args ...string) (string, error) {
	return d.RunEnv(ctx, dir, nil, args...)
}

// RunEnv is Run with env added to afm's own environment.
func (execDocker) RunEnv(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	//nolint:gosec // G204: docker with afm's own arguments; project names come from checked keys.
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Dir = dir
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		return string(out), dockerFailed(fmt.Errorf("docker %s: %w: %s", strings.Join(args, " "), err, msg), msg)
	}
	return string(out), nil
}

// composeFile is where afm keeps a project's rewritten Compose config: under
// the root, never in the worktree, where a builder could commit it.
func (m *Manager) composeFile(project string) string {
	return filepath.Join(m.cfg.Root, ".compose", project+".json")
}

func (m *Manager) project(key string) string {
	return projectName(m.cfg.Run, key)
}

// ProjectName is the Compose project a ticket's stack runs as in the named
// run, so readers of the stack (resource readings) find the one afm made.
func ProjectName(run, key string) string {
	return projectName(run, key)
}

// compose runs a Compose command on the ticket's project and afm's config.
// It runs from the root, since the worktree may already be gone; afm's
// config holds absolute paths.
func (m *Manager) compose(ctx context.Context, sb Sandbox, args ...string) (string, error) {
	full := append([]string{"compose", "-p", sb.Project, "-f", m.composeFile(sb.Project), "--project-directory", sb.Dir}, args...)
	return m.docker.Run(ctx, m.cfg.Root, full...) //nolint:wrapcheck // Run names the command
}

// startStack brings the ticket's project up and ready. A failed health
// check or setup tears it down and tries once more; a second failure stops
// the containers, keeping volumes for a person to look at.
func (m *Manager) startStack(ctx context.Context, sb Sandbox) (Sandbox, error) {
	sb.Project = m.project(sb.Key)
	sb.InStack = m.cfg.Stack.Runner != nil
	if m.cfg.BeforeStack != nil {
		m.cfg.BeforeStack(ctx, sb.Key)
	}
	sb, err := m.bringUp(ctx, sb)
	if err != nil {
		m.record(ctx, sb.Key, EventStack, m.status(sb, HealthFailed, err.Error()))
		return sb, err
	}
	m.runSetupChecks(ctx, sb)
	m.record(ctx, sb.Key, EventStack, m.status(sb, HealthHealthy, ""))
	return sb, nil
}

func (m *Manager) bringUp(ctx context.Context, sb Sandbox) (Sandbox, error) {
	if err := m.writeCompose(ctx, sb); err != nil {
		return sb, fmt.Errorf("sandbox %s: %w", sb.Key, err)
	}
	if m.cfg.Stack.Runner != nil {
		// Idempotent: the cache outlives every ticket.
		if _, err := m.docker.Run(ctx, m.cfg.Root, "volume", "create", cacheVolume); err != nil {
			return sb, fmt.Errorf("sandbox %s: make the check cache: %w", sb.Key, err)
		}
	}
	if err := m.up(ctx, sb); err != nil {
		if _, derr := m.compose(ctx, sb, "down", "--volumes", "--remove-orphans"); derr != nil {
			return sb, fmt.Errorf("sandbox %s: %w; tearing down: %w", sb.Key, err, derr)
		}
		if err := m.up(ctx, sb); err != nil {
			_, serr := m.compose(context.WithoutCancel(ctx), sb, "stop")
			return sb, errors.Join(fmt.Errorf("sandbox %s: stack failed twice: %w", sb.Key, err), serr)
		}
	}
	out, err := m.compose(ctx, sb, "ps", "--format", "json")
	if err != nil {
		return sb, fmt.Errorf("sandbox %s: list ports: %w", sb.Key, err)
	}
	if sb.Services, err = parsePS(out); err != nil {
		return sb, fmt.Errorf("sandbox %s: %w", sb.Key, err)
	}
	if err := m.forward(ctx, sb.Project, sb.Services); err != nil {
		return sb, fmt.Errorf("sandbox %s: %w", sb.Key, err)
	}
	return sb, nil
}

// writeCompose resolves the repo's Compose files under the ticket's project
// name and writes afm's isolated copy.
func (m *Manager) writeCompose(ctx context.Context, sb Sandbox) error {
	args := []string{"compose", "-p", sb.Project, "--project-directory", sb.Dir}
	for _, f := range m.cfg.Stack.Files {
		if !filepath.IsAbs(f) {
			f = filepath.Join(sb.Dir, f)
		}
		args = append(args, "-f", f)
	}
	out, err := runEnv(ctx, m.docker, sb.Dir, []string{WorktreeVar + "=" + sb.Dir}, append(args, "config", "--format", "json")...)
	if err != nil {
		return fmt.Errorf("read the stack: %w", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(out), &cfg); err != nil {
		return fmt.Errorf("read the stack: %w", err)
	}
	cfg, err = isolate(cfg, sb.Project, m.cfg.Stack.SetupService)
	if err != nil {
		return fmt.Errorf("isolate the stack: %w", err)
	}
	if r := m.cfg.Stack.Runner; r != nil {
		gitDir, err := run(ctx, sb.Dir, nil, "rev-parse", "--path-format=absolute", "--git-common-dir")
		if err != nil {
			return fmt.Errorf("find the repo's git directory: %w", err)
		}
		pinned := *r
		// Pinned, so the namespace and each later in-stack check run this
		// image even once its tag is rebuilt.
		pinned.Image = pinImage(ctx, m.docker, m.cfg.Root, sb.Project, r.Image)
		if err := intoNamespace(cfg, sb.Project, sb.Dir, gitDir, pinned); err != nil {
			return fmt.Errorf("isolate the stack: %w", err)
		}
	}
	path := m.composeFile(sb.Project)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return fmt.Errorf("write the stack: %w", err)
	}
	return saveCompose(path, cfg)
}

// up starts the project, waits for its health checks, then runs setup.
func (m *Manager) up(ctx context.Context, sb Sandbox) error {
	wait := m.cfg.Stack.WaitTimeout
	if wait <= 0 {
		wait = 5 * time.Minute
	}
	if err := m.timed(ctx, "stack up", func() (string, error) {
		return m.compose(ctx, sb, "up", "--detach", "--wait", "--wait-timeout", strconv.Itoa(int(wait.Seconds())))
	}); err != nil {
		return fmt.Errorf("health check: %w", err)
	}
	if m.cfg.Stack.SetupService == "" {
		return nil
	}
	args := append([]string{"--profile", setupService, "run", "--rm", "--no-deps", "-T", setupService}, m.cfg.Stack.Setup...)
	if err := m.timed(ctx, "setup", func() (string, error) { return m.compose(ctx, sb, args...) }); err != nil {
		return fmt.Errorf("setup: %w", err)
	}
	return nil
}

// removeStack removes the ticket's project with its volumes, and afm's copy
// of its config. A project already removed is left alone.
func (m *Manager) removeStack(ctx context.Context, sb Sandbox) error {
	if m.cfg.Stack == nil {
		return nil
	}
	return m.removeProject(ctx, sb, m.project(sb.Key))
}

// removeProject removes one Compose project of the ticket, which may be an
// earlier run's, with its volumes and afm's copy of its config.
func (m *Manager) removeProject(ctx context.Context, sb Sandbox, project string) error {
	sb.Project = project
	m.unforward(sb.Project)
	path := m.composeFile(sb.Project)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if _, err := m.compose(ctx, sb, "down", "--volumes", "--remove-orphans"); err != nil {
		return fmt.Errorf("sandbox %s: remove containers: %w", sb.Key, err)
	}
	// A tag left behind only keeps an old image on the disk, so a failure
	// is logged rather than holding the teardown.
	if err := unpin(ctx, m.docker, m.cfg.Root, sb.Project); err != nil {
		m.log.Warn("remove the stack's pin tags", "ticket", sb.Key, "err", err)
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("sandbox %s: remove compose file: %w", sb.Key, err)
	}
	m.record(ctx, sb.Key, EventStack, m.status(sb, HealthRemoved, ""))
	return nil
}
