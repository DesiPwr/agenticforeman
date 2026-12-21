package workerjoin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/claudecli"
	"github.com/DesiPwr/agenticforeman/internal/disk"
	"github.com/DesiPwr/agenticforeman/internal/resources"
)

// Run runs a command and returns what it printed, or an error carrying
// what it said on stderr.
type Run func(ctx context.Context, name string, args ...string) (string, error)

func runCommand(ctx context.Context, name string, args ...string) (string, error) {
	//nolint:gosec // G204: only claude, gh and docker, with afm's own arguments and the conductor's repo names.
	cmd := exec.CommandContext(ctx, name, args...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errOut.String())
		if msg == "" {
			msg = strings.TrimSpace(out.String())
		}
		if msg != "" {
			return "", fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, firstLine(msg))
		}
		return "", fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return out.String(), nil
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// Machine reads this machine through its own tools: the Claude Code CLI,
// the GitHub CLI and Docker, each on its owner's own login, which it never
// reads. Home is where disk space is read.
type Machine struct {
	Home string
	Run  Run
}

var _ Prober = Machine{}

func (m Machine) run(ctx context.Context, name string, args ...string) (string, error) {
	if m.Run != nil {
		return m.Run(ctx, name, args...)
	}
	return runCommand(ctx, name, args...)
}

// ClaudeLogin is claude auth status passing.
func (m Machine) ClaudeLogin(ctx context.Context) error {
	_, err := m.run(ctx, "claude", "auth", "status")
	return err
}

// PlanUsage is the week's usage claude -p /usage reports.
func (m Machine) PlanUsage(ctx context.Context) (float64, error) {
	out, err := m.run(ctx, "claude", "-p", "/usage")
	if err != nil {
		return 0, err
	}
	return claudecli.ParseWeekly(out) //nolint:wrapcheck // it says what it could not read
}

var ghAccount = regexp.MustCompile(`(?:account|as)\s+([A-Za-z0-9-]+)`)

// GitHubLogin is the account gh auth status says it is logged in as.
func (m Machine) GitHubLogin(ctx context.Context) (string, error) {
	out, err := m.run(ctx, "gh", "auth", "status")
	if err != nil {
		return "", err
	}
	if g := ghAccount.FindStringSubmatch(out); g != nil {
		return g[1], nil
	}
	return "", fmt.Errorf("gh auth status names no account: %s", firstLine(out))
}

// CanPush reads the repo's permissions for the logged-in account.
func (m Machine) CanPush(ctx context.Context, repo string) (bool, error) {
	out, err := m.run(ctx, "gh", "api", "repos/"+repo)
	if err != nil {
		return false, err
	}
	// Push has no tag: encoding/json matches GitHub's push field by name, and a
	// tag naming it would read as a git push to the rule that only
	// internal/github pushes.
	var r struct {
		Permissions struct {
			Push bool
		} `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		return false, fmt.Errorf("read %s's permissions: %w", repo, err)
	}
	return r.Permissions.Push, nil
}

// DockerMemoryMB is the memory Docker may use, which docker info gives
// only while Docker runs.
func (m Machine) DockerMemoryMB(ctx context.Context) (int, error) {
	out, err := m.run(ctx, "docker", "info", "--format", "{{.MemTotal}}")
	if err != nil {
		return 0, err
	}
	b, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	if err != nil || b <= 0 {
		return 0, fmt.Errorf("docker info memory %q is not a size", strings.TrimSpace(out))
	}
	return int(b >> 20), nil
}

// MemoryMB is the machine's memory.
func (Machine) MemoryMB(ctx context.Context) (int, error) {
	b := resources.MemoryTotal(ctx)
	if b <= 0 {
		return 0, fmt.Errorf("the OS did not say how much memory there is")
	}
	return int(b >> 20), nil
}

// CPUs are the machine's CPUs.
func (Machine) CPUs() int { return runtime.NumCPU() }

// DiskFreeMB is the free space where the machine keeps its work.
func (m Machine) DiskFreeMB(ctx context.Context) (int, error) {
	s, err := disk.Reader{Path: m.Home}.Read(ctx)
	if err != nil {
		return 0, err //nolint:wrapcheck // it names the path
	}
	return int(s.HostFree >> 20), nil
}

// Connectors are the MCP servers claude mcp list names.
func (m Machine) Connectors(ctx context.Context) ([]string, error) {
	out, err := m.run(ctx, "claude", "mcp", "list")
	if err != nil {
		return nil, err
	}
	var names []string
	for line := range strings.Lines(out) {
		name, rest, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok || name == "" || strings.ContainsAny(name, " {\"") || rest == "" {
			continue
		}
		names = append(names, name)
	}
	return names, nil
}
