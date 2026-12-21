// Package sandbox gives each ticket its own git worktree off the remote base
// branch, so tickets build side by side without touching each other or the
// operator's own checkout. A repo with a Docker Compose stack also gets its
// own copy of the stack per ticket, with its own database and ports.
package sandbox

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/cmdout"
	"github.com/DesiPwr/agenticforeman/internal/disk"
	"github.com/DesiPwr/agenticforeman/internal/naming"
)

// Config names the operator's clone, where worktrees go (outside the clone),
// and the remote base branch every worktree starts from. Stack, when set, is
// the repo's Compose recipe; Run names the run, and each ticket's Compose
// project is "<run>-<ticket>". Docker defaults to the docker CLI. Log, when
// set, hears about what goes wrong without stopping a sandbox. Branch names
// a ticket's branch from its key and title, in the pack's shape; nil keeps
// afm's own.
type Config struct {
	Repo   string
	Root   string
	Base   string
	Remote string
	Run    string
	Stack  *Stack
	Docker Docker
	Log    *slog.Logger
	Branch func(key, title string) string
	// Record, when set, hears each change to a ticket's stack and each
	// in-stack check, as one of the stack events with its body as JSON.
	Record func(ctx context.Context, key, kind, body string)
	// Prepare are shell commands run on the host in each new or resumed
	// worktree before its stack and builder start, such as fetching a
	// git-ignored file the tests need.
	Prepare []string
	// Disk, when set, holds each in-stack check until both disks have room,
	// and stops one that takes either under its floor, removing the stack.
	Disk *disk.Guard
	// Admit, when set, holds each in-stack check until the check queue
	// admits it on this machine, and is told what the check ran.
	Admit Admitter
	// BeforeStack, when set, hears each ticket's stack about to start,
	// before any of it runs, such as to look at its check-runner image.
	BeforeStack func(ctx context.Context, key string)
}

// Sandbox is one ticket's worktree and branch, and its stack if the repo has
// one.
type Sandbox struct {
	Key      string
	Branch   string
	Dir      string
	Project  string     // Compose project; empty with no stack
	Services []Endpoint // published ports; empty with no stack, or one in a namespace
	InStack  bool       // the stack shares one network namespace with a check runner
	Kept     bool       // Create found the ticket's worktree already there, as a stall left it
}

// Manager creates and retires sandboxes. Git operations on the shared
// repository are serialised, because concurrent worktree and ref changes can
// collide on git's lock files. Docker operations are not: each ticket's
// project is its own.
type Manager struct {
	cfg    Config
	mu     sync.Mutex
	now    func() time.Time
	docker Docker
	fwd    forwarders
	log    *slog.Logger
	// observe, set only during a Try, hears each step of bringing the
	// stack up.
	observe func(TryStep)
}

var keyPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*-[0-9]+$`)

// New checks cfg and creates the worktree root if needed.
func New(cfg Config) (*Manager, error) {
	if cfg.Base == "" || cfg.Remote == "" {
		return nil, errors.New("sandbox: base branch and remote are required")
	}
	if cfg.Stack != nil && strings.TrimSpace(cfg.Run) == "" {
		return nil, errors.New("sandbox: a stack needs a run name for its Compose projects")
	}
	top, err := run(context.Background(), cfg.Repo, nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("sandbox: %s is not a git checkout: %w", cfg.Repo, err)
	}
	root, err := filepath.Abs(cfg.Root)
	if err != nil {
		return nil, fmt.Errorf("sandbox: root %s: %w", cfg.Root, err)
	}
	if err := os.MkdirAll(root, 0o750); err != nil {
		return nil, fmt.Errorf("sandbox: create root: %w", err)
	}
	if err := outside(root, top); err != nil {
		return nil, err
	}
	cfg.Repo, cfg.Root = top, root
	docker := cfg.Docker
	if docker == nil {
		docker = execDocker{}
	}
	log := cfg.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	if cfg.Branch == nil {
		cfg.Branch = naming.Shapes{}.BranchName
	}
	return &Manager{cfg: cfg, now: time.Now, docker: docker, log: log}, nil
}

// outside refuses a root inside the checkout, where every worktree would show
// up in the operator's git status.
func outside(root, top string) error {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return fmt.Errorf("sandbox: root %s: %w", root, err)
	}
	rel, err := filepath.Rel(top, realRoot)
	if err != nil {
		return fmt.Errorf("sandbox: root %s: %w", root, err)
	}
	if rel == "." || !strings.HasPrefix(rel, "..") {
		return fmt.Errorf("sandbox: root %s is inside the checkout %s", root, top)
	}
	return nil
}

// Create returns the ticket's sandbox, making its worktree on a new branch
// off the freshly fetched remote base if it does not exist yet. Calling it
// again for the same ticket returns the existing worktree untouched. With a
// stack, it then brings the ticket's Compose project up and ready; on an
// error the returned sandbox still names the worktree, so it can be kept.
func (m *Manager) Create(ctx context.Context, key, title string) (Sandbox, error) {
	return m.create(ctx, key, title, "", false)
}

// CreateFresh is Create on a new branch, named as Create names it plus
// suffix, made from the base: a ticket a tester sent back is built again
// beside its merged branch. A worktree already on that branch is kept; one
// on another branch is refused, since its work is not this build's.
func (m *Manager) CreateFresh(ctx context.Context, key, title, suffix string) (Sandbox, error) {
	return m.create(ctx, key, title, suffix, true)
}

// CreateOn is Create on a branch the ticket already had, as when afm takes
// up a ticket it stopped building or whose pull request an earlier run left
// open: the local branch, else the remote's, else one new from the base. A
// worktree already on that branch is kept; one on another is refused.
func (m *Manager) CreateOn(ctx context.Context, key, branch string) (Sandbox, error) {
	return m.createOn(ctx, key, branch, true)
}

func (m *Manager) create(ctx context.Context, key, title, suffix string, fresh bool) (Sandbox, error) {
	return m.createOn(ctx, key, m.cfg.Branch(key, title)+suffix, fresh)
}

func (m *Manager) createOn(ctx context.Context, key, branch string, fresh bool) (Sandbox, error) {
	sb, err := m.worktree(ctx, key, branch, fresh)
	if err != nil {
		return sb, mark(err, ErrWorktree)
	}
	// Before the stack, so files it fetches are there for the stack too.
	if err := m.prepare(ctx, sb); err != nil || m.cfg.Stack == nil {
		return sb, err
	}
	sb, err = m.startStack(ctx, sb)
	return sb, mark(err, ErrStack)
}

func (m *Manager) worktree(ctx context.Context, key, branch string, fresh bool) (Sandbox, error) {
	if !keyPattern.MatchString(key) {
		return Sandbox{}, fmt.Errorf("sandbox: %q is not a ticket key", key)
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	sb := Sandbox{Key: key, Branch: branch, Dir: m.dir(key)}
	if got, ok, err := m.registered(ctx, sb.Dir); err != nil {
		return Sandbox{}, err
	} else if ok {
		if fresh && got != branch {
			return Sandbox{}, fmt.Errorf("sandbox %s: a worktree is still at %s on %s, not %s", key, sb.Dir, got, branch)
		}
		sb.Branch, sb.Kept = got, true
		return sb, nil
	}

	if _, err := m.git(ctx, "fetch", "--quiet", m.cfg.Remote, m.cfg.Base); err != nil {
		return Sandbox{}, fmt.Errorf("sandbox %s: fetch base: %w", key, err)
	}
	args := []string{"worktree", "add", "--quiet", sb.Dir, sb.Branch}
	if m.branchExists(ctx, sb.Branch) {
		m.fastForward(ctx, sb.Branch)
	} else {
		// --no-track: an upstream of the base branch would let a plain push
		// land on it.
		args = []string{"worktree", "add", "--quiet", "--no-track", "-b", sb.Branch, sb.Dir, m.startPoint(ctx, sb.Branch)}
	}
	if _, err := m.git(ctx, args...); err != nil {
		return Sandbox{}, fmt.Errorf("sandbox %s: add worktree: %w", key, err)
	}
	return sb, nil
}

// dir is the ticket's worktree.
func (m *Manager) dir(key string) string {
	return filepath.Join(m.cfg.Root, strings.ToLower(key))
}

// registered reports whether git already has a worktree at dir, and its branch.
func (m *Manager) registered(ctx context.Context, dir string) (string, bool, error) {
	out, err := m.git(ctx, "worktree", "list", "--porcelain")
	if err != nil {
		return "", false, fmt.Errorf("sandbox: list worktrees: %w", err)
	}
	want := resolve(dir)
	for _, block := range strings.Split(out, "\n\n") {
		var path, branch string
		for _, line := range strings.Split(block, "\n") {
			if p, ok := strings.CutPrefix(line, "worktree "); ok {
				path = p
			}
			if b, ok := strings.CutPrefix(line, "branch refs/heads/"); ok {
				branch = b
			}
		}
		if path != "" && resolve(path) == want {
			return branch, true, nil
		}
	}
	return "", false, nil
}

func (m *Manager) branchExists(ctx context.Context, branch string) bool {
	_, err := m.git(ctx, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	return err == nil
}

// fastForward moves a local branch no worktree holds up to the remote's
// branch of that name, when the remote only adds to it: GitHub may have
// merged the base into the pull request (afm asks it to), and a builder
// working on the older copy could not push. git refuses a fetch that is
// not a fast-forward, so a local branch with commits of its own is kept as
// it is; a branch the remote lacks stays as well.
func (m *Manager) fastForward(ctx context.Context, branch string) {
	ref := "refs/heads/" + branch
	_, _ = m.git(ctx, "fetch", "--quiet", m.cfg.Remote, ref+":"+ref)
}

// startPoint is where a branch missing here starts: the remote's branch of
// that name, which a pull request may have open with its work, else the
// base. Pushing a branch recut from the base over the remote's would be
// refused, as afm never force pushes.
func (m *Manager) startPoint(ctx context.Context, branch string) string {
	remote := m.cfg.Remote + "/" + branch
	if _, err := m.git(ctx, "fetch", "--quiet", m.cfg.Remote, "+refs/heads/"+branch+":refs/remotes/"+remote); err == nil {
		return remote
	}
	return m.cfg.Remote + "/" + m.cfg.Base
}

// resolve follows symlinks where it can, so paths compare equal however
// they were spelled (on macOS, /var is /private/var).
func resolve(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return filepath.Clean(path)
}

// git runs git in the operator's repository.
func (m *Manager) git(ctx context.Context, args ...string) (string, error) {
	return run(ctx, m.cfg.Repo, nil, args...)
}

// run runs git in dir with extra environment. Git never prompts: an
// unattended run has nobody to answer.
func run(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	//nolint:gosec // G204: git with afm's own arguments; keys are checked against keyPattern.
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), "GIT_TERMINAL_PROMPT=0"), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, cmdout.Why(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}
