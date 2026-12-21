package checkoutput

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// A builder's shell command can write any file, and only a before and after
// look at the worktree says which. The look before is kept in the
// worktree's git directory, where git status never shows it, until the
// command's post hook reads it: each hook call is its own process.
//
// A look cannot tell the command's writes from a check's made meanwhile, so
// the two never overlap in one worktree. A running check leaves a mark in
// the git directory too: a command that finds one is held, and a check that
// finds a look waits for its command to finish. Each side writes its own
// mark before it reads the other's, so when both start at once the command
// is held and the check goes on.

// unsafeName is what may not go in a saved look's file name.
var unsafeName = regexp.MustCompile(`[^A-Za-z0-9_.-]`)

const (
	looksDir  = "afm-commands"
	checksDir = "afm-checks"
	// staleLook is past the CLI's longest shell command, so a look left by a
	// command whose post hook never ran stops holding checks even when its
	// transcript cannot say the command is over, as when the CLI died.
	staleLook = 11 * time.Minute
	// staleCheck is past any check's timeout, so a mark left by a conductor
	// that died mid-check stops holding commands.
	// It is the limit of a mark that names no timeout of its own.
	staleCheck = 2 * time.Hour
	// HoldGrace is how long past its own timeout a check's mark still holds
	// commands: its runner stops it at the timeout, so a mark older than
	// that was left by a check that never took it away.
	HoldGrace = time.Minute
	waitPoll  = 100 * time.Millisecond
)

// Running is a check marked running in a worktree: its name, the request
// it answers when run_check asked for it, when it started and how long it
// may run (zero: it gave no timeout of its own).
type Running struct {
	Check   string        `json:"check"`
	Request int64         `json:"request,omitempty"`
	Started time.Time     `json:"started"`
	Timeout time.Duration `json:"timeout,omitempty"`
}

// Overdue reports whether r is more than HoldGrace past its timeout at now,
// or past staleCheck when it has none: its runner would have stopped it by
// then, so its mark was left behind and holds nothing.
func (r Running) Overdue(now time.Time) bool {
	return now.After(r.Started.Add(cmp.Or(r.Timeout, staleCheck) + HoldGrace))
}

// CheckRunningError is BeforeCommand's answer when a check is running in the
// worktree: the command is to be held until it finishes.
type CheckRunningError struct{ Running }

func (e *CheckRunningError) Error() string {
	if e.Started.IsZero() {
		return fmt.Sprintf("the check %s is running in this worktree", e.Check)
	}
	return fmt.Sprintf("the check %s, started at %s (%s ago), is running in this worktree", e.Check,
		e.Started.UTC().Format(time.RFC3339), time.Since(e.Started).Round(time.Second))
}

// Command is one shell command of a builder's, as its hooks see it.
type Command struct {
	// ID names the command across its hook calls.
	ID string
	// Line is the command as the builder ran it, for a check's wait to name.
	Line string
	// Transcript and ToolUseID are the CLI's transcript and the call's id in
	// it: the transcript records the call's result once it is over, so a
	// command whose post hook never came stops holding checks.
	Transcript, ToolUseID string
}

// look is the worktree before a command, and the command.
type look struct {
	Files      snapshot  `json:"files"`
	Command    string    `json:"command,omitempty"`
	Started    time.Time `json:"started"`
	Transcript string    `json:"transcript,omitempty"`
	ToolUseID  string    `json:"tool_use_id,omitempty"`
}

// BeforeCommand saves how dir looks before the shell command c, so
// AfterCommand can say what it wrote. While a check runs in dir it saves
// nothing and returns a *CheckRunningError. A check's mark holds nothing
// once ended says the check is over, as when its result was delivered, or
// once it is overdue: either mark is taken away, and the overdue ones are
// returned for the caller to log as afm's own fault. ended may be nil.
func BeforeCommand(ctx context.Context, dir string, c Command, ended func(Running) bool) ([]Running, error) {
	gitDir, err := gitDirOf(ctx, dir)
	if err != nil {
		return nil, err
	}
	snap, err := take(ctx, dir, false)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(gitDir, looksDir, unsafeName.ReplaceAllString(c.ID, "_")+".json")
	l := look{Files: snap, Command: c.Line, Started: time.Now(), Transcript: c.Transcript, ToolUseID: c.ToolUseID}
	if err := writeJSON(path, l); err != nil {
		return nil, fmt.Errorf("save the worktree's look: %w", err)
	}
	overdue, check, ok := runningCheck(gitDir, ended)
	if ok {
		_ = os.Remove(path)
		return overdue, &CheckRunningError{Running: check}
	}
	return overdue, nil
}

// AfterCommand is the files the shell command id created, changed or put
// back since BeforeCommand saw dir, sorted. No check ran meanwhile, so they
// are the command's. It fails when there was no look before.
func AfterCommand(ctx context.Context, dir, id string) ([]string, error) {
	gitDir, err := gitDirOf(ctx, dir)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(gitDir, looksDir, unsafeName.ReplaceAllString(id, "_")+".json")
	body, err := os.ReadFile(path) //nolint:gosec // G304: a path afm made in the worktree's git directory.
	if err != nil {
		return nil, fmt.Errorf("read the worktree's look before the command: %w", err)
	}
	defer func() { _ = os.Remove(path) }()
	var l look
	if err := json.Unmarshal(body, &l); err != nil {
		return nil, fmt.Errorf("read the worktree's look before the command: %w", err)
	}
	return changedSince(ctx, dir, l.Files)
}

func changedSince(ctx context.Context, dir string, before snapshot) ([]string, error) {
	after, err := take(ctx, dir, false)
	if err != nil {
		return nil, err
	}
	files, err := changes(ctx, dir, before, after)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, f := range files {
		paths = append(paths, f.Path)
	}
	// A file changed before and clean or gone after was written too.
	for p := range before {
		if _, ok := after[p]; !ok {
			paths = append(paths, p)
		}
	}
	slices.Sort(paths)
	return paths, nil
}

// markCheck notes check m running in dir, once the builder's commands
// running there have finished, and returns what takes the note away and
// the wait, nil when no command was running. A note that cannot be made
// leaves the check to run as before.
func markCheck(ctx context.Context, dir string, m Running) (func(), *Wait) {
	name := m.Check
	gitDir, err := gitDirOf(ctx, dir)
	if err != nil {
		return func() {}, nil
	}
	path := filepath.Join(gitDir, checksDir, fmt.Sprintf("%d-%d.json", os.Getpid(), time.Now().UnixNano()))
	m.Started = time.Now()
	if err := writeJSON(path, m); err != nil {
		return func() {}, nil
	}
	done := func() { _ = os.Remove(path) }
	started := time.Now()
	running := newCommands(filepath.Join(gitDir, looksDir))
	waited := map[string]WaitedCommand{}
	for {
		cmds := running.now()
		if len(cmds) == 0 {
			break
		}
		for _, c := range cmds {
			waited[c.ID] = c
		}
		select {
		case <-ctx.Done():
			return done, waitOf(name, waited, started)
		case <-time.After(waitPoll):
		}
	}
	return done, waitOf(name, waited, started)
}

func waitOf(check string, waited map[string]WaitedCommand, started time.Time) *Wait {
	if len(waited) == 0 {
		return nil
	}
	w := &Wait{Check: check, WaitedMS: time.Since(started).Milliseconds()}
	for _, c := range waited {
		w.Commands = append(w.Commands, c)
	}
	slices.SortFunc(w.Commands, func(a, b WaitedCommand) int { return strings.Compare(a.ID, b.ID) })
	return w
}

// runningCheck is a check marked running in gitDir that holds commands,
// with the overdue marks it took away on the way. The mark of a check
// ended says is over is taken away too.
func runningCheck(gitDir string, ended func(Running) bool) ([]Running, Running, bool) {
	dir := filepath.Join(gitDir, checksDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, Running{}, false
	}
	var overdue []Running
	now := time.Now()
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		body, err := os.ReadFile(path) //nolint:gosec // G304: a path in afm's own directory.
		if err != nil {
			continue // the check finished meanwhile
		}
		var m Running
		if json.Unmarshal(body, &m) != nil {
			continue
		}
		switch {
		case m.Overdue(now):
			_ = os.Remove(path)
			overdue = append(overdue, m)
		case ended != nil && ended(m):
			_ = os.Remove(path)
		default:
			return overdue, m, true
		}
	}
	return overdue, Running{}, false
}

// fresh is the files in dir written within maxAge.
func fresh(dir string, maxAge time.Duration) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || time.Since(info.ModTime()) > maxAge {
			continue
		}
		out = append(out, filepath.Join(dir, e.Name()))
	}
	return out
}

func writeJSON(path string, v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err //nolint:wrapcheck // callers say what they saved
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err //nolint:wrapcheck // as above
	}
	return os.WriteFile(path, body, 0o600) //nolint:wrapcheck // as above
}

func gitDirOf(ctx context.Context, dir string) (string, error) {
	out, err := gitOut(ctx, dir, "", "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}
