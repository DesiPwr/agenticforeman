package link

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// fakeCommands answers each command line with fixed output.
type fakeCommands map[string]string

func (f fakeCommands) run(_ context.Context, name string, args ...string) (string, error) {
	line := strings.Join(append([]string{name}, args...), " ")
	out, ok := f[line]
	if !ok {
		return "", errors.New("no such command: " + line)
	}
	return out, nil
}

const fw = "/usr/libexec/ApplicationFirewall/socketfilterfw"

func TestTheMacFirewallNamesTheSettingThatBlocksWorkers(t *testing.T) {
	bin := "/Users/ann/.afm/bin/afm"
	tests := []struct {
		name  string
		cmds  fakeCommands
		wants []string
	}{
		{"firewall off", fakeCommands{fw + " --getglobalstate": "Firewall is disabled. (State = 0)"}, nil},
		{"afm allowed", fakeCommands{
			fw + " --getglobalstate":       "Firewall is enabled. (State = 1)",
			fw + " --getblockall":          "Block all DISABLED! ",
			fw + " --getappblocked " + bin: "The application " + bin + " is permitted",
		}, nil},
		{"block all on", fakeCommands{
			fw + " --getglobalstate":       "Firewall is enabled. (State = 1)",
			fw + " --getblockall":          "Firewall is set to block all non-essential incoming connections",
			fw + " --getappblocked " + bin: "The application " + bin + " is permitted",
		}, []string{"Block all incoming connections", "System Settings"}},
		{"afm blocked", fakeCommands{
			fw + " --getglobalstate":       "Firewall is enabled. (State = 1)",
			fw + " --getblockall":          "Block all DISABLED! ",
			fw + " --getappblocked " + bin: "The application " + bin + " is blocked from incoming connections",
		}, []string{"Allow incoming connections", bin, "--unblockapp"}},
		{"afm not listed", fakeCommands{
			fw + " --getglobalstate":       "Firewall is enabled. (State = 1)",
			fw + " --getblockall":          "Block all DISABLED! ",
			fw + " --getappblocked " + bin: "The application is not part of the firewall",
		}, []string{"--add " + bin}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			blocked, setting, err := MacFirewall{Run: tt.cmds.run}.Blocks(context.Background(), bin, 7443)
			if err != nil {
				t.Fatal(err)
			}
			if blocked != (len(tt.wants) > 0) {
				t.Fatalf("blocked %v (%q)", blocked, setting)
			}
			for _, w := range tt.wants {
				if !strings.Contains(setting, w) {
					t.Errorf("setting %q does not name %q", setting, w)
				}
			}
		})
	}
}

func TestUFWNamesTheRuleThatLetsWorkersIn(t *testing.T) {
	tests := []struct {
		name    string
		status  string
		blocked bool
	}{
		{"inactive", "Status: inactive", false},
		{"allows incoming", "Status: active\nDefault: allow (incoming), allow (outgoing)", false},
		{"port allowed", "Status: active\nDefault: deny (incoming), allow (outgoing)\n\nTo  Action  From\n7443/tcp  ALLOW IN  Anywhere", false},
		{"denies incoming", "Status: active\nDefault: deny (incoming), allow (outgoing)\n\nTo  Action  From\n22/tcp  ALLOW IN  Anywhere", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			blocked, setting, err := UFW{Run: fakeCommands{"ufw status verbose": tt.status}.run}.Blocks(context.Background(), "/usr/bin/afm", 7443)
			if err != nil {
				t.Fatal(err)
			}
			if blocked != tt.blocked || (blocked && !strings.Contains(setting, "sudo ufw allow 7443/tcp")) {
				t.Fatalf("blocked %v, %q", blocked, setting)
			}
		})
	}
}

// blockingFirewall is a firewall that blocks incoming connections.
type blockingFirewall struct{ err error }

func (b blockingFirewall) Blocks(context.Context, string, int) (bool, string, error) {
	if b.err != nil {
		return false, "", b.err
	}
	return true, `turn on "Allow incoming connections" for afm`, nil
}

func TestAFirewallThatBlocksWorkersProducesTheMessageNamingTheSetting(t *testing.T) {
	ctx := context.Background()
	msg := CheckFirewall(ctx, blockingFirewall{}, "/bin/afm", 7443)
	for _, w := range []string{"firewall", "7443", "workers", `"Allow incoming connections"`} {
		if !strings.Contains(msg, w) {
			t.Errorf("message %q does not name %q", msg, w)
		}
	}
	if msg := CheckFirewall(ctx, blockingFirewall{err: errors.New("needs root")}, "/bin/afm", 7443); !strings.Contains(msg, "could not check") {
		t.Errorf("an unreadable firewall gave %q", msg)
	}
	if msg := CheckFirewall(ctx, nil, "/bin/afm", 7443); msg != "" {
		t.Errorf("no firewall gave %q", msg)
	}
	if SystemFirewall() == nil {
		t.Log("this system has no firewall afm knows")
	}
}
