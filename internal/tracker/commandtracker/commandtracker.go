// Package commandtracker is a tracker.Tracker that runs a program the
// operator names, for trackers afm has no adapter for. Each call runs the
// program once, with no shell, sending {"method": ..., "args": {...}} on stdin
// and reading one JSON reply from stdout. The contract is written down in
// docs/contracts/command-tracker.md.
//
// The program only fetches and writes. afm keeps the rules: it sorts tickets
// into ready, blocked and held itself, and reads every write back through the
// program's get before reporting it done.
package commandtracker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/safeenv"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// DefaultTimeout is how long one call may run when Config.Timeout is zero.
const DefaultTimeout = 30 * time.Second

// stderrLines is how many of the program's last stderr lines an error keeps.
const stderrLines = 5

// errNotFoundCode is the reply error that means the ticket does not exist.
const errNotFoundCode = "not_found"

// errBadRequestCode is the reply error of a request the program does not
// take, such as a method it does not have.
const errBadRequestCode = "bad_request"

// errBadRequest is wrapped by a reply of errBadRequestCode.
var errBadRequest = errors.New(errBadRequestCode)

// Config names the program and how to run it.
type Config struct {
	// Program is the absolute path of the program to run.
	Program string
	// Args are passed to every call as they are, before nothing else.
	Args []string
	// Env is the program's environment; nil means afm's own. afm's keys
	// (LINEAR_API_KEY, GH_TOKEN, GITHUB_TOKEN) are always taken out.
	Env []string
	// Timeout caps one call; zero means DefaultTimeout.
	Timeout time.Duration
	// Closed are the statuses a ticket is closed in without its work done,
	// such as "WONT DO": a blocker in one holds nobody.
	Closed []string
}

// Tracker runs the configured program for each call.
type Tracker struct {
	cfg Config
}

// New checks cfg and returns a tracker that runs its program.
func New(cfg Config) (*Tracker, error) {
	switch {
	case cfg.Program == "":
		return nil, errors.New("command tracker: no program configured")
	case !filepath.IsAbs(cfg.Program):
		return nil, fmt.Errorf("command tracker: program %q must be an absolute path", cfg.Program)
	case cfg.Timeout < 0:
		return nil, fmt.Errorf("command tracker: timeout %s is negative", cfg.Timeout)
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = DefaultTimeout
	}
	if cfg.Env == nil {
		cfg.Env = os.Environ()
	}
	return &Tracker{cfg: cfg}, nil
}

type request struct {
	Method string `json:"method"`
	Args   any    `json:"args"`
}

// replyError is the part of every reply that says the call failed.
type replyError struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

// call runs the program for method and decodes its reply into out. A reply
// of not_found wraps tracker.ErrNotFound; every other failure names the
// method and carries the end of the program's stderr.
func (t *Tracker) call(ctx context.Context, method string, args, out any) error {
	stdout, stderr, err := t.run(ctx, request{Method: method, Args: args})
	if err != nil {
		return fmt.Errorf("command tracker %s: %w%s", method, err, stderrNote(stderr))
	}
	var re replyError
	if err := json.Unmarshal(stdout, &re); err != nil {
		return fmt.Errorf("command tracker %s: reply is not valid JSON: %w%s", method, err, stderrNote(stderr))
	}
	// The message is the program's text, so it is cut like stderr.
	msg := lastLines(re.Message)
	if re.Error == errNotFoundCode {
		return fmt.Errorf("command tracker %s: %s: %w", method, msg, tracker.ErrNotFound)
	}
	if re.Error == errBadRequestCode {
		return fmt.Errorf("command tracker %s: %w: %s%s", method, errBadRequest, msg, stderrNote(stderr))
	}
	if re.Error != "" {
		return fmt.Errorf("command tracker %s: %s: %s%s", method, re.Error, msg, stderrNote(stderr))
	}
	if err := json.Unmarshal(stdout, out); err != nil {
		return fmt.Errorf("command tracker %s: reply does not fit: %w%s", method, err, stderrNote(stderr))
	}
	return nil
}

// run starts the program with req on stdin and waits for it, up to the
// timeout. The program gets its own process group so a timeout also stops
// whatever it started.
func (t *Tracker) run(ctx context.Context, req request) (stdout, stderr []byte, err error) {
	in, err := json.Marshal(req)
	if err != nil {
		return nil, nil, fmt.Errorf("encode request: %w", err)
	}
	runCtx, cancel := context.WithTimeout(ctx, t.cfg.Timeout)
	defer cancel()
	//nolint:gosec // G204: running the operator's configured program is the point; no shell is involved.
	cmd := exec.CommandContext(runCtx, t.cfg.Program, t.cfg.Args...)
	cmd.Env = safeenv.Without(t.cfg.Env)
	cmd.Stdin = bytes.NewReader(in)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second

	err = cmd.Run()
	switch {
	case ctx.Err() != nil:
		return nil, errOut.Bytes(), ctx.Err()
	case errors.Is(runCtx.Err(), context.DeadlineExceeded):
		return nil, errOut.Bytes(), fmt.Errorf("timed out after %s", t.cfg.Timeout)
	case err != nil:
		return nil, errOut.Bytes(), fmt.Errorf("run %s: %w", t.cfg.Program, err)
	}
	return out.Bytes(), errOut.Bytes(), nil
}

// stderrNote is the last few lines of stderr, ready to end an error, or
// nothing when stderr is empty.
func stderrNote(stderr []byte) string {
	s := lastLines(string(stderr))
	if s == "" {
		return ""
	}
	return " (stderr: " + s + ")"
}

// lastLines is s trimmed and cut to its last stderrLines lines.
func lastLines(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > stderrLines {
		lines = lines[len(lines)-stderrLines:]
	}
	return strings.Join(lines, "\n")
}
