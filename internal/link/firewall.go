package link

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

// Firewall says whether this machine's firewall would block workers from
// reaching afm at bin on port, and if so the setting that lets them in.
type Firewall interface {
	Blocks(ctx context.Context, bin string, port int) (blocked bool, setting string, err error)
}

// CheckFirewall is what the operator is told when the conductor starts
// listening for workers: the setting to allow when fw would block them,
// that it could not be checked, or "" when nothing blocks them.
func CheckFirewall(ctx context.Context, fw Firewall, bin string, port int) string {
	if fw == nil {
		return ""
	}
	blocked, setting, err := fw.Blocks(ctx, bin, port)
	switch {
	case err != nil:
		return fmt.Sprintf("afm could not check this machine's firewall (%v): if it blocks incoming connections on port %d, workers cannot reach this conductor", err, port)
	case blocked:
		return fmt.Sprintf("this machine's firewall would block workers from reaching this conductor on port %d: %s", port, setting)
	}
	return ""
}

// SystemFirewall is the firewall afm knows on this system, nil for none.
func SystemFirewall() Firewall {
	switch runtime.GOOS {
	case "darwin":
		return MacFirewall{}
	case "linux":
		return UFW{}
	}
	return nil
}

// runner runs a command and returns its output.
type runner func(ctx context.Context, name string, args ...string) (string, error)

func runCommand(ctx context.Context, name string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput() //nolint:gosec // G204: the system's own firewall tool
	if err != nil {
		return string(out), fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return string(out), nil
}

// macFirewallTool is macOS's application firewall's command line.
const macFirewallTool = "/usr/libexec/ApplicationFirewall/socketfilterfw"

// MacFirewall is macOS's application firewall. Run is how it runs the
// firewall's tool, the real one when nil.
type MacFirewall struct {
	Run runner
}

// Blocks reads the firewall's state, whether it blocks every incoming
// connection, and whether it lets afm in. A binary it does not list is
// blocked too: afm serves headless, so nobody is there to answer the
// prompt macOS shows when it first listens.
func (m MacFirewall) Blocks(ctx context.Context, bin string, _ int) (bool, string, error) {
	run := m.Run
	if run == nil {
		run = runCommand
	}
	state, err := run(ctx, macFirewallTool, "--getglobalstate")
	if err != nil {
		return false, "", err
	}
	if !strings.Contains(strings.ToLower(state), "enabled") {
		return false, "", nil
	}
	all, err := run(ctx, macFirewallTool, "--getblockall")
	if err != nil {
		return false, "", err
	}
	if blockAll(all) {
		return true, `in System Settings > Network > Firewall > Options, turn off "Block all incoming connections"`, nil
	}
	app, err := run(ctx, macFirewallTool, "--getappblocked", bin)
	if err != nil {
		return false, "", err
	}
	if strings.Contains(strings.ToLower(app), "permitted") {
		return false, "", nil
	}
	return true, fmt.Sprintf(`in System Settings > Network > Firewall > Options, set %s to "Allow incoming connections", or run: sudo %s --add %s --unblockapp %s`,
		bin, macFirewallTool, bin, bin), nil
}

func blockAll(out string) bool {
	o := strings.ToLower(out)
	return strings.Contains(o, "block all non-essential") || (strings.Contains(o, "block all") && strings.Contains(o, "enabled"))
}

// UFW is Linux's uncomplicated firewall. Run is how it runs ufw, the real
// one when nil. Reading its status needs root, so as another user the
// check says it could not be made.
type UFW struct {
	Run runner
}

// Blocks reads ufw's status: active, denying incoming connections by
// default, with no rule allowing port.
func (u UFW) Blocks(ctx context.Context, _ string, port int) (bool, string, error) {
	run := u.Run
	if run == nil {
		run = runCommand
	}
	out, err := run(ctx, "ufw", "status", "verbose")
	if err != nil {
		return false, "", err
	}
	if !strings.Contains(out, "Status: active") || !regexp.MustCompile(`(deny|reject) \(incoming\)`).MatchString(out) {
		return false, "", nil
	}
	allowed := regexp.MustCompile(`(?m)^` + strconv.Itoa(port) + `(/tcp)?\s+ALLOW`)
	if allowed.MatchString(out) {
		return false, "", nil
	}
	return true, fmt.Sprintf("allow the port with: sudo ufw allow %d/tcp", port), nil
}
