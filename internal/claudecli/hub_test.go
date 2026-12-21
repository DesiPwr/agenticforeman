package claudecli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// tokenLog is a real store that also remembers the tokens it issued and
// revoked, so a test can follow one token through a turn.
type tokenLog struct {
	*store.Store
	mu      sync.Mutex
	issued  map[string]store.HubToken
	revoked []string
}

func (l *tokenLog) IssueHubToken(ctx context.Context, t store.HubToken) (string, error) {
	secret, err := l.Store.IssueHubToken(ctx, t)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.issued[secret] = t
	return secret, err
}

func (l *tokenLog) RevokeHubToken(ctx context.Context, runID int64, secret string) error {
	l.mu.Lock()
	l.revoked = append(l.revoked, secret)
	l.mu.Unlock()
	return l.Store.RevokeHubToken(ctx, runID, secret)
}

type hubSetup struct {
	a      *Adapter
	rec    string
	tokens *tokenLog
	run    store.Run
	home   string
}

// testAdapter returns an adapter over the fake CLI whose HOME holds a fake
// credentials file, so a test can check nothing ever carries its contents.
func testAdapter(t *testing.T) hubSetup {
	t.Helper()
	return testAdapterWith(t, func(*HubConfig) {})
}

// testAdapterWith is testAdapter with its hub config changed by edit.
func testAdapterWith(t *testing.T, edit func(*HubConfig)) hubSetup {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	run, err := st.CreateRun(ctx, store.Run{Epic: "DEV-1", StartedBy: "naresh", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".claude", ".credentials.json"), []byte(`{"token":"cred-secret-123"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := t.TempDir()
	r, err := New(Config{
		Bin: os.Args[0], TimeCap: 10 * time.Second, UsageMax: 0.8,
		Env: []string{fakeMode + "=run", "FAKE_RECORD=" + rec, "HOME=" + home},
	})
	if err != nil {
		t.Fatal(err)
	}
	tokens := &tokenLog{Store: st, issued: map[string]store.HubToken{}}
	cfg := HubConfig{
		RunID: run.ID, Tokens: tokens, TokenEnv: "AFM_HUB_TOKEN",
		MCPConfig: func(token string) ([]byte, error) {
			return json.Marshal(map[string]any{"mcpServers": map[string]any{"afm": map[string]any{
				"command": "/bin/afm", "args": []string{"hub"}, "env": map[string]string{"AFM_HUB_TOKEN": token},
			}}})
		},
		HookCommand: func(event, root string) string { return "/bin/afm hook " + event + " --root " + root },
		ToolTimeout: 45 * time.Minute,
	}
	edit(&cfg)
	a, err := NewAdapter(r, cfg)
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	return hubSetup{a: a, rec: rec, tokens: tokens, run: run, home: home}
}

var builderAgent = runtime.Agent{Role: "builder", Name: "builder-DEV-1", Ticket: "DEV-1"}

func flagValue(args []string, flag string) string {
	i := slices.Index(args, flag)
	if i < 0 || i+1 >= len(args) {
		return ""
	}
	return args[i+1]
}

func TestAdapterGivesTheAgentAHubTokenAndRevokesIt(t *testing.T) {
	h := testAdapter(t)
	ctx := context.Background()
	dir := t.TempDir()

	if _, err := h.a.Start(ctx, runtime.Request{Dir: dir, Prompt: "ok hub", Agent: builderAgent}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if len(h.tokens.issued) != 1 {
		t.Fatalf("%d tokens issued, want 1", len(h.tokens.issued))
	}
	var token string
	for secret, who := range h.tokens.issued {
		token = secret
		if who != (store.HubToken{RunID: h.run.ID, Role: "builder", Agent: "builder-DEV-1", Ticket: "DEV-1"}) {
			t.Errorf("token issued for %+v, want the agent's identity", who)
		}
	}
	fr := readRecord(t, h.rec, "hub")
	if !strings.Contains(fr.MCPConfig, token) {
		t.Errorf("MCP config %q does not carry the token", fr.MCPConfig)
	}
	if !slices.Contains(fr.Args, "--strict-mcp-config") || flagValue(fr.Args, "--mcp-config") == "" {
		t.Errorf("args %q, want --mcp-config and --strict-mcp-config", fr.Args)
	}
	if !slices.Contains(fr.Env, "AFM_HUB_TOKEN="+token) {
		t.Error("the CLI's environment lacks the token its hooks read")
	}
	// The token ends with the agent's process.
	if !slices.Equal(h.tokens.revoked, []string{token}) {
		t.Errorf("revoked %v, want the agent's token", h.tokens.revoked)
	}
	if _, err := h.tokens.HubTokenFor(ctx, h.run.ID, token); !errors.Is(err, store.ErrRevoked) {
		t.Errorf("HubTokenFor after the turn = %v, want ErrRevoked", err)
	}
	// The files holding it are gone too.
	if _, err := os.Stat(flagValue(fr.Args, "--mcp-config")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("MCP config file left behind: %v", err)
	}
}

// The CLI waits for a hub call as long as afm says, so run_check returns a
// long check's result rather than the CLI giving up on it.
func TestAdapterLetsAHubCallRunAsLongAsACheck(t *testing.T) {
	h := testAdapter(t)
	if _, err := h.a.Start(context.Background(), runtime.Request{Dir: t.TempDir(), Prompt: "ok hub", Agent: builderAgent}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if fr := readRecord(t, h.rec, "hub"); !slices.Contains(fr.Env, "MCP_TOOL_TIMEOUT=2700000") {
		t.Errorf("env %q lacks MCP_TOOL_TIMEOUT=2700000 (45 minutes)", fr.Env)
	}
}

func TestAdapterWiresTheThreeHooks(t *testing.T) {
	h := testAdapter(t)
	dir := t.TempDir()
	if _, err := h.a.Start(context.Background(), runtime.Request{Dir: dir, Prompt: "ok hub", Agent: builderAgent}); err != nil {
		t.Fatal(err)
	}
	fr := readRecord(t, h.rec, "hub")
	var s struct {
		Hooks map[string][]struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Type    string `json:"type"`
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal([]byte(fr.Settings), &s); err != nil {
		t.Fatalf("settings %q: %v", fr.Settings, err)
	}
	want := map[string]string{
		"PreToolUse":  "/bin/afm hook pre-tool-use --root " + dir,
		"PostToolUse": "/bin/afm hook post-tool-use --root " + dir,
		"Stop":        "/bin/afm hook stop --root " + dir,
	}
	for event, cmd := range want {
		m := s.Hooks[event]
		if len(m) != 1 || len(m[0].Hooks) != 1 || m[0].Hooks[0].Type != "command" || m[0].Hooks[0].Command != cmd {
			t.Errorf("%s hooks = %+v, want one command %q", event, m, cmd)
		}
	}
	// Every tool call, not only edits: a contract change pauses a consumer
	// at whatever it calls next.
	if m := s.Hooks["PreToolUse"]; len(m) == 1 && m[0].Matcher != "*" {
		t.Errorf("PreToolUse matcher = %q, want every tool", m[0].Matcher)
	}
	// A shell command that exits non-zero gets PostToolUseFailure rather
	// than PostToolUse, and its running mark must still go.
	fail := "/bin/afm hook post-tool-use-failure --root " + dir
	if m := s.Hooks["PostToolUseFailure"]; len(m) != 1 || m[0].Matcher != "Bash" || len(m[0].Hooks) != 1 || m[0].Hooks[0].Command != fail {
		t.Errorf("PostToolUseFailure hooks = %+v, want %q on Bash", m, fail)
	}
	if strings.Contains(fr.Settings, h.tokens.revoked[0]) {
		t.Error("settings carry the token; only the MCP config and the environment should")
	}
}

func TestAdapterRevokesTheTokenWhenTheTurnFails(t *testing.T) {
	h := testAdapter(t)
	if _, err := h.a.Start(context.Background(), runtime.Request{Dir: t.TempDir(), Prompt: "errorresult x", Agent: builderAgent}); err == nil {
		t.Fatal("Start succeeded, want the agent's failure")
	}
	if len(h.tokens.issued) != 1 || len(h.tokens.revoked) != 1 {
		t.Errorf("issued %d, revoked %d; want the one token revoked", len(h.tokens.issued), len(h.tokens.revoked))
	}
}

func TestAdapterResumesBySessionID(t *testing.T) {
	h := testAdapter(t)
	res, err := h.a.Resume(context.Background(), runtime.Request{Dir: t.TempDir(), SessionID: "sess-7", Prompt: "ok hub", Agent: builderAgent})
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	fr := readRecord(t, h.rec, "hub")
	if flagValue(fr.Args, "--resume") != "sess-7" || res.SessionID != "sess-7" {
		t.Errorf("args %q, session %q; want sess-7 resumed", fr.Args, res.SessionID)
	}
	if _, err := h.a.Resume(context.Background(), runtime.Request{Prompt: "ok x", Agent: builderAgent}); err == nil {
		t.Error("Resume without a session id succeeded, want an error")
	}
}

func TestAdapterRunsAnAgentWithoutAHubPlainly(t *testing.T) {
	h := testAdapter(t)
	if _, err := h.a.Start(context.Background(), runtime.Request{Dir: t.TempDir(), Prompt: "ok plain"}); err != nil {
		t.Fatal(err)
	}
	fr := readRecord(t, h.rec, "plain")
	if slices.Contains(fr.Args, "--mcp-config") || slices.Contains(fr.Args, "--settings") || len(h.tokens.issued) != 0 {
		t.Errorf("args %q, %d tokens; want no hub for an agent with no identity", fr.Args, len(h.tokens.issued))
	}
}

func TestAdapterDeclaresEveryCapability(t *testing.T) {
	h := testAdapter(t)
	if got := h.a.Capabilities(); !slices.Equal(got, runtime.All()) || h.a.Name() != "claude-cli" {
		t.Errorf("%s capabilities = %v, want all of %v", h.a.Name(), got, runtime.All())
	}
	if _, err := NewAdapter(nil, HubConfig{}); err == nil {
		t.Error("NewAdapter with nothing set succeeded, want an error")
	}
}

// The CLI is run as installed, finding its own login: afm passes HOME
// through, adds only flags, and no credential reaches anything it writes.
func TestAdapterNeverHandlesCredentials(t *testing.T) {
	h := testAdapter(t)
	if _, err := h.a.Start(context.Background(), runtime.Request{Dir: t.TempDir(), Prompt: "ok hub", Agent: builderAgent}); err != nil {
		t.Fatal(err)
	}
	fr := readRecord(t, h.rec, "hub")
	if !slices.Contains(fr.Env, "HOME="+h.home) {
		t.Error("HOME was not passed through, so the CLI could not find its own login")
	}
	all := strings.Join(append(append(fr.Args, fr.Env...), fr.MCPConfig, fr.Settings, fr.Stdin), "\n")
	if strings.Contains(all, "cred-secret-123") || strings.Contains(all, ".credentials.json") {
		t.Error("the credential file's contents or name reached the CLI's arguments, environment or config")
	}
	for _, a := range fr.Args {
		if !strings.HasPrefix(a, "-") && a != flagValue(fr.Args, prevFlag(fr.Args, a)) {
			t.Errorf("argument %q is not a flag or a flag's value: the CLI must run unmodified", a)
		}
	}
}

// prevFlag returns the argument before a in args.
func prevFlag(args []string, a string) string {
	i := slices.Index(args, a)
	if i <= 0 {
		return ""
	}
	return args[i-1]
}

func TestStreamEventsReachOnEvent(t *testing.T) {
	r, _ := testRunner(t, 10*time.Second)
	var got []runtime.Event
	_, err := r.Start(context.Background(), runtime.Request{Dir: t.TempDir(), Prompt: "tools t", OnEvent: func(e runtime.Event) { got = append(got, e) }})
	if err != nil {
		t.Fatal(err)
	}
	kinds := make([]string, len(got))
	for i, e := range got {
		kinds[i] = e.Kind
	}
	want := []string{runtime.EventSession, runtime.EventText, runtime.EventToolUse, runtime.EventTurnEnd}
	if !slices.Equal(kinds, want) {
		t.Fatalf("event kinds = %v, want %v", kinds, want)
	}
	if got[0].SessionID != "sess-new" || got[1].Text != "Editing." || got[2].Tool != "Edit" ||
		!strings.Contains(string(got[2].Input), "api/x.go") || !strings.Contains(got[3].Text, "afm-report") {
		t.Errorf("events = %+v", got)
	}
}

// The CLI adds a "Co-Authored-By: Claude" trailer to an agent's commits by
// default, and this repo's CLAUDE.md forbids AI attribution trailers. An agent
// cannot take one out afterwards (history rewrites are refused), so the
// settings must turn it off before the agent commits.
func TestAgentsCommitWithoutAttribution(t *testing.T) {
	h := testAdapter(t)
	if _, err := h.a.Start(context.Background(), runtime.Request{Dir: t.TempDir(), Prompt: "ok hub", Agent: builderAgent}); err != nil {
		t.Fatal(err)
	}
	var s map[string]json.RawMessage
	if err := json.Unmarshal([]byte(readRecord(t, h.rec, "hub").Settings), &s); err != nil {
		t.Fatal(err)
	}
	if got := string(s["includeCoAuthoredBy"]); got != "false" {
		t.Errorf("settings includeCoAuthoredBy = %q, want false", got)
	}
}

// A repo's own .claude/settings.json could switch every hook off with
// disableAllHooks, afm's guards with them; afm's --settings outrank it.
func TestReposCannotSwitchAfmsHooksOff(t *testing.T) {
	h := testAdapter(t)
	if _, err := h.a.Start(context.Background(), runtime.Request{Dir: t.TempDir(), Prompt: "ok hub", Agent: builderAgent}); err != nil {
		t.Fatal(err)
	}
	var s map[string]json.RawMessage
	if err := json.Unmarshal([]byte(readRecord(t, h.rec, "hub").Settings), &s); err != nil {
		t.Fatal(err)
	}
	if got := string(s["disableAllHooks"]); got != "false" {
		t.Errorf("settings disableAllHooks = %q, want false", got)
	}
}

// A hook call that fails, whether afm cannot start or afm says why, is
// logged by the server under the turn's ticket and role, so a gate whose
// hooks never decide anything shows in the log.
func TestFailedHookCallsAreLoggedWithTicketAndRole(t *testing.T) {
	reviewer := runtime.Agent{Role: "reviewer", Name: "reviewer-DEV-1", Ticket: "DEV-1"}
	for name, hook := range map[string]string{
		"afm cannot start": "/no/such/afm hook pre-tool-use",
		"afm says why":     `echo 'pre-tool-use: read input: unexpected EOF' >> "$AFM_HOOK_LOG"; exit 2`,
	} {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			h := testAdapterWith(t, func(c *HubConfig) {
				c.HookCommand = func(string, string) string { return hook }
				c.HookLogEnv = "AFM_HOOK_LOG"
				c.Log = slog.New(slog.NewTextHandler(&logs, nil))
			})
			if _, err := h.a.Start(context.Background(), runtime.Request{Dir: t.TempDir(), Prompt: "hook x", Agent: reviewer}); err != nil {
				t.Fatal(err)
			}
			got := logs.String()
			for _, want := range []string{"afm hook failed", "ticket=DEV-1", "role=reviewer", "pre-tool-use"} {
				if !strings.Contains(got, want) {
					t.Errorf("log %q lacks %q", got, want)
				}
			}
		})
	}
}

// A hook call that succeeds logs nothing.
func TestHookCallsThatSucceedLogNothing(t *testing.T) {
	var logs bytes.Buffer
	h := testAdapterWith(t, func(c *HubConfig) {
		c.HookCommand = func(string, string) string { return "true" }
		c.HookLogEnv = "AFM_HOOK_LOG"
		c.Log = slog.New(slog.NewTextHandler(&logs, nil))
	})
	if _, err := h.a.Start(context.Background(), runtime.Request{Dir: t.TempDir(), Prompt: "hook x", Agent: builderAgent}); err != nil {
		t.Fatal(err)
	}
	if logs.Len() != 0 {
		t.Errorf("log = %q, want nothing", logs.String())
	}
}
