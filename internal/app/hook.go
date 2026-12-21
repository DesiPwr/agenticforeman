package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/gatecmd"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/testcmd"
)

// Hook answers one Claude CLI hook for the agent o.Token was issued for. Like
// the hub, it never creates a store, and a bad token gets no answer: the
// refusal is logged and returned.
func Hook(ctx context.Context, o cli.HookOptions, r io.Reader, w io.Writer) error {
	if o.Network() {
		return forwardHook(ctx, o, r, w)
	}
	st, err := openExisting(ctx, o.Store, o.RunID)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	s, err := hubFor(ctx, st, cli.HubOptions{Store: o.Store, RunID: o.RunID, Token: o.Token})
	if err != nil {
		return refuse(ctx, st, o.RunID, err)
	}
	if o.TestCommand != "" {
		t, err := testcmd.Parse(o.TestCommand)
		if err != nil {
			return fmt.Errorf("hook: %w", err)
		}
		s = s.WithTestCommand(t)
	}
	if o.ReadOnly != "" {
		s = s.WithReadOnly(o.ReadOnly)
	}
	if len(o.GateCommands) > 0 {
		s = s.WithGateCommands(o.GateCommands)
	}
	if len(o.Granted) > 0 {
		s = s.WithGranted(o.Granted)
	}
	return s.Hook(ctx, o.Event, o.Root, r, w) //nolint:wrapcheck // hook errors name the event
}

// openExisting opens the store at path, the default when empty, refusing to
// create one and checking it has the run: hooks and the hub only serve runs
// afm already recorded.
func openExisting(ctx context.Context, path string, runID int64) (*store.Store, error) {
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("find home directory: %w", err)
		}
		path = filepath.Join(home, ".afm", "afm.db")
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("no store at %s", path)
	}
	st, err := store.Open(ctx, path)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors name the file already
	}
	if _, err := st.GetRun(ctx, runID); err != nil {
		_ = st.Close()
		return nil, err //nolint:wrapcheck // the error names the run
	}
	return st, nil
}

// hookCommand returns the shell command the CLI runs for each hook event, for
// an agent of one run working in root, with the run's one-test command if it
// has one, the reference copies' directory no edit may land in, if any, and
// the command patterns among the pack's gate_tools, which the reviewer may
// run. The token is not on it: the hook reads it from the environment the
// CLI passes on.
func hookCommand(afm, storePath string, runID int64, testCommand, readOnly string, gateTools []string) func(event, root string) string {
	return func(event, root string) string {
		parts := []string{afm, "hook", event, "--store", storePath, "--run", strconv.FormatInt(runID, 10), "--root", root}
		if testCommand != "" {
			parts = append(parts, "--test-command", testCommand)
		}
		if readOnly != "" {
			parts = append(parts, "--read-only", readOnly)
		}
		for _, tool := range gateTools {
			if p, ok := gatecmd.Pattern(tool); ok {
				parts = append(parts, "--gate-command", p)
			}
		}
		for i, p := range parts {
			parts[i] = shellQuote(p)
		}
		return strings.Join(parts, " ")
	}
}

// referenceRoot is where reference repos' read-only copies are kept: beside
// afm's store (~/.afm/refs by default), outside every worktree, so a copy
// is never committed or pushed. Every agent's edit guard refuses edits
// there, whether or not the run has any.
func referenceRoot(storePath string) string {
	return filepath.Join(filepath.Dir(storePath), "refs")
}

// shellQuote quotes s for a POSIX shell.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
