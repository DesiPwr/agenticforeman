package claudecli

import (
	"bytes"
	"context"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// qaArgs are QA's flags as the review gate gives them: dontAsk with its
// granted tools.
var qaArgs = []string{"--permission-mode", "dontAsk", "--allowedTools",
	"Read,Grep,Bash(git diff *),Bash(make test),Bash(make test *),mcp__afm__stack_test"}

// A QA turn started as the gate starts it gets what a named reviewer turn
// gets: afm's --settings with its hooks, the hub's MCP config alone and a
// hub token in its environment; and the hook learns the shell commands it
// was granted. Before, QA was started unnamed and got none.
func TestAQATurnGetsTheReviewersHubAndHooks(t *testing.T) {
	h := testAdapterWith(t, func(c *HubConfig) { c.GrantedEnv = "AFM_HOOK_GRANTED" })
	d, err := runtime.NewDriver(h.a, h.tokens.Store, runtime.DriverConfig{RunID: h.run.ID})
	if err != nil {
		t.Fatal(err)
	}
	ctx, dir := context.Background(), t.TempDir()
	if _, err := d.Start(ctx, runtime.Request{Dir: dir, Prompt: "ok rev", Agent: runtime.ReviewerFor("DEV-1")}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Start(ctx, runtime.Request{Dir: dir, Prompt: "ok qa", Args: qaArgs, Agent: runtime.QAFor("DEV-1")}); err != nil {
		t.Fatal(err)
	}
	rev, qa := readRecord(t, h.rec, "rev"), readRecord(t, h.rec, "qa")
	if qa.Settings == "" || qa.Settings != rev.Settings {
		t.Errorf("QA's --settings = %q, want the reviewer's %q", qa.Settings, rev.Settings)
	}
	if qa.MCPConfig == "" || !slices.Contains(qa.Args, "--strict-mcp-config") {
		t.Errorf("QA's args %q, want the hub's MCP config alone", qa.Args)
	}
	var qaToken bool
	for secret, who := range h.tokens.issued {
		if who == (store.HubToken{RunID: h.run.ID, Role: "qa", Agent: "qa-DEV-1", Ticket: "DEV-1"}) {
			qaToken = slices.Contains(qa.Env, "AFM_HUB_TOKEN="+secret) && strings.Contains(qa.MCPConfig, secret)
		}
	}
	if !qaToken {
		t.Errorf("issued %v; want a token for qa-DEV-1 in QA's environment and MCP config", h.tokens.issued)
	}
	if !slices.Contains(qa.Env, "AFM_HOOK_GRANTED=git diff *\nmake test\nmake test *") {
		t.Errorf("QA's environment lacks its granted shell commands for the hook: %q", qa.Env)
	}
}

// A failed hook call in QA's session is logged under its name and ticket,
// as the reviewer's is.
func TestQAsFailedHookCallsAreLoggedUnderItsName(t *testing.T) {
	var logs bytes.Buffer
	ctx, dir := context.Background(), t.TempDir()
	h2 := testAdapterWith(t, func(c *HubConfig) {
		c.HookCommand = func(string, string) string { return "/no/such/afm hook pre-tool-use" }
		c.HookLogEnv = "AFM_HOOK_LOG"
		c.Log = slog.New(slog.NewTextHandler(&logs, nil))
	})
	if _, err := h2.a.Start(ctx, runtime.Request{Dir: dir, Prompt: "hook qa", Args: qaArgs, Agent: runtime.QAFor("DEV-1")}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"afm hook failed", "ticket=DEV-1", "role=qa", "agent=qa-DEV-1"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("log %q lacks %q", logs.String(), want)
		}
	}
}

// grantedPatterns are the Bash patterns of a turn's --allowedTools, and
// none without that flag.
func TestGrantedPatterns(t *testing.T) {
	for _, c := range []struct {
		args []string
		want []string
	}{
		{qaArgs, []string{"git diff *", "make test", "make test *"}},
		{[]string{"--allowedTools", "Read", "--allowedTools", "Bash(go test *)"}, []string{"go test *"}},
		{[]string{"--permission-mode", "dontAsk"}, nil},
		{[]string{"--allowedTools"}, nil},
	} {
		if got := grantedPatterns(c.args); !slices.Equal(got, c.want) {
			t.Errorf("grantedPatterns(%q) = %q, want %q", c.args, got, c.want)
		}
	}
}
