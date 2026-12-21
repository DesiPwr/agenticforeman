package claudecli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/safeenv"
)

// errMCPStatusUnread is a `claude mcp get` whose output names no status,
// such as a CLI that prints it otherwise: the server is not taken as up.
var errMCPStatusUnread = errors.New("claude mcp get printed no status")

// ProbeMCP tries an operator's MCP server as Claude Code finds it in dir,
// the repo: `claude mcp get` starts it and says whether it connected. It
// returns nil only when the CLI says it did. A server that starts but
// cannot reach its host may still say so; the retry it brings then meets
// the host again and is held again.
func (r *Runner) ProbeMCP(ctx context.Context, dir, server string) error {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	//nolint:gosec // G204: the configured CLI with afm's own arguments and a server name from the pack.
	cmd := exec.CommandContext(ctx, r.cfg.Bin, "mcp", "get", server)
	cmd.Dir = dir
	cmd.Env = safeenv.Without(r.cfg.Env)
	var stdout bytes.Buffer
	stderr := &tail{max: 4096}
	cmd.Stdout, cmd.Stderr = &stdout, stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("claude mcp get %s: %w: %s", server, err, strings.TrimSpace(stderr.String()))
	}
	return mcpStatus(server, stdout.String())
}

// mcpStatus reads the Status line of `claude mcp get`: nil for a server
// that connected, else an error saying what it printed.
func mcpStatus(server, out string) error {
	for _, line := range strings.Split(out, "\n") {
		status, ok := strings.CutPrefix(strings.TrimSpace(line), "Status:")
		if !ok {
			continue
		}
		status = strings.TrimSpace(status)
		if strings.Contains(status, "Connected") && !strings.Contains(strings.ToLower(status), "not") {
			return nil
		}
		return fmt.Errorf("claude mcp get %s: %s", server, status)
	}
	return fmt.Errorf("%w for %s: %s", errMCPStatusUnread, server, firstLines(out, 300))
}
