package hub

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/checkoutput"
	"github.com/DesiPwr/agenticforeman/internal/checkrun"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// dyingCheckEnv makes the test binary a conductor that dies mid-check: it
// starts the check its value names in a worktree, says so, and waits to be
// killed, so the check's mark is left behind as a killed afm leaves it.
const dyingCheckEnv = "AFM_HUB_DYING_CHECK"

// dyingCheck is what dyingCheckEnv names.
type dyingCheck struct {
	Dir, Ready string
	Mark       checkoutput.Running
}

func TestMain(m *testing.M) {
	if v := os.Getenv(dyingCheckEnv); v != "" {
		var d dyingCheck
		if json.Unmarshal([]byte(v), &d) != nil {
			os.Exit(2)
		}
		_, _ = checkoutput.RunMarked(context.Background(), d.Dir, d.Mark, func() {
			if os.WriteFile(d.Ready, nil, 0o600) != nil {
				os.Exit(2)
			}
			select {}
		})
		os.Exit(2)
	}
	os.Exit(m.Run())
}

// killedMidCheck runs check m in dir in a conductor process, and kills
// that process once the check has started, leaving its mark behind.
func killedMidCheck(t *testing.T, dir string, m checkoutput.Running) {
	t.Helper()
	ready := filepath.Join(t.TempDir(), "ready")
	v, _ := json.Marshal(dyingCheck{Dir: dir, Ready: ready, Mark: m})
	cmd := exec.CommandContext(context.Background(), os.Args[0]) //nolint:gosec // G204: the test binary itself.
	cmd.Env = append(os.Environ(), dyingCheckEnv+"="+string(v))
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	awaitState(t, "the dying conductor to start its check", func() bool {
		_, err := os.Stat(ready)
		return err == nil
	})
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
}

// oneTestSet records DEV-1's checks with a one-test command that runs in
// dir, a git worktree, so its checks mark themselves running there.
func (f fixture) oneTestSet(t *testing.T, dir string) {
	t.Helper()
	body, _ := json.Marshal(checkrun.Set{Dir: dir, TestCommand: "echo ran {test} {package}", Timeout: time.Minute})
	if _, err := f.st.AppendEvent(context.Background(), store.Event{RunID: f.run.ID, Kind: checkrun.EventChecks, Subject: "DEV-1", Body: string(body)}); err != nil {
		t.Fatal(err)
	}
}

// A builder's one-test check whose result was delivered holds none of its
// shell commands, even when an earlier run of the same check, cut short by
// a conductor that died, left its mark in the worktree (the
// delivered result left the builder's next commands held).
func TestABashCommandRightAfterACheckIsDeliveredIsNotHeld(t *testing.T) {
	f := newFixture(t)
	dir := baseWorktree(t)
	f.oneTestSet(t, dir)
	killedMidCheck(t, dir, checkoutput.Running{Check: "test TestMerge", Request: 1, Timeout: time.Minute})
	f.conductor(t)
	builder := f.builder(t)

	got := checkResult(t, builder.Call(context.Background(), "run_check", json.RawMessage(`{"test": "TestMerge", "package": "./x"}`)))
	if !got.Passed || got.Name != "test TestMerge" {
		t.Fatalf("result = %+v", got)
	}
	if len(f.kindsOf(t, checkrun.EventDelivered)) != 1 {
		t.Fatal("the check's result was not recorded as delivered")
	}
	if out := bash(t, builder, dir, "git merge origin/main"); out != nil {
		t.Errorf("a command right after the check's result was delivered = %v, want it to go ahead", out)
	}
}

// A hold names the check and when it started; a mark more than a minute
// past its check's timeout holds nothing, and its release is logged once
// as afm's own fault.
func TestAHoldNamesItsCheckAndAnOverdueOneIsReleasedAsAFault(t *testing.T) {
	f := newFixture(t)
	dir := baseWorktree(t)
	killedMidCheck(t, dir, checkoutput.Running{Check: "make test", Request: 7, Timeout: time.Minute})
	builder := f.builder(t)

	reason, _ := specific(bash(t, builder, dir, "go vet ./..."))["permissionDecisionReason"].(string)
	started := markStarted(t, dir)
	if !strings.Contains(reason, "make test") || !strings.Contains(reason, "started at "+started.UTC().Format(time.RFC3339)) {
		t.Fatalf("hold reason = %q, want the check and when it started", reason)
	}

	setMarkStarted(t, dir, time.Now().Add(-time.Minute-checkoutput.HoldGrace-time.Second))
	if out := bash(t, builder, dir, "go vet ./..."); out != nil {
		t.Errorf("a command under an overdue hold = %v, want it to go ahead", out)
	}
	if out := bash(t, builder, dir, "go vet ./..."); out != nil {
		t.Errorf("a second command = %v, want it to go ahead", out)
	}
	faults := f.kindsOf(t, EventCheckHoldOverdue)
	if len(faults) != 1 {
		t.Fatalf("check_hold_overdue events = %+v, want one", faults)
	}
	var h HoldOverdue
	if err := json.Unmarshal([]byte(faults[0].Body), &h); err != nil {
		t.Fatal(err)
	}
	if h.Fault != "afm" || h.Check.Check != "make test" || h.Check.Request != 7 || h.Ticket != "DEV-1" || h.HeldFor < time.Minute {
		t.Errorf("fault = %+v, want make test's hold, afm's fault", h)
	}
}

// markFile is the one check mark in dir's git directory.
func markFile(t *testing.T, dir string) string {
	t.Helper()
	marks, err := filepath.Glob(filepath.Join(dir, ".git", "afm-checks", "*.json"))
	if err != nil || len(marks) != 1 {
		t.Fatalf("check marks = %v (%v), want one", marks, err)
	}
	return marks[0]
}

func markStarted(t *testing.T, dir string) time.Time {
	t.Helper()
	body, err := os.ReadFile(markFile(t, dir)) //nolint:gosec // G304: a test's own worktree.
	if err != nil {
		t.Fatal(err)
	}
	var m checkoutput.Running
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	return m.Started
}

// setMarkStarted moves the mark's start back, as if it had been there that
// long.
func setMarkStarted(t *testing.T, dir string, at time.Time) {
	t.Helper()
	path := markFile(t, dir)
	body, err := os.ReadFile(path) //nolint:gosec // G304: a test's own worktree.
	if err != nil {
		t.Fatal(err)
	}
	var m checkoutput.Running
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	m.Started = at
	body, _ = json.Marshal(m)
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
}
