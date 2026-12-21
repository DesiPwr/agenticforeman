package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"

	"github.com/DesiPwr/agenticforeman/internal/cmdout"
)

// ErrPrepare marks a prepare step that failed. No builder can fix it, as
// none has started: the ticket is held for a person with the step's output.
var ErrPrepare = errors.New("a prepare step failed")

// prepare runs the pack's prepare steps in the ticket's worktree, in order,
// on the host with afm's own permissions, stopping at the first that fails.
// They run on every Create, so a resumed worktree gets steps added since.
func (m *Manager) prepare(ctx context.Context, sb Sandbox) error {
	for _, step := range m.cfg.Prepare {
		//nolint:gosec // G204: the operator's own pack names the command.
		cmd := exec.CommandContext(ctx, "sh", "-c", step)
		cmd.Dir = sb.Dir
		cmd.Env = append(os.Environ(), "AFM_WORKTREE="+sb.Dir, "AFM_TICKET="+sb.Key)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("sandbox %s: %w: %q: %w\n%s", sb.Key, ErrPrepare, step, err, cmdout.Why(string(out)))
		}
		m.log.Info("prepared worktree", "ticket", sb.Key, "step", step)
	}
	return nil
}
