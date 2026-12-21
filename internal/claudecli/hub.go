package claudecli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// TokenStore issues and revokes the hub tokens agents get. *store.Store is
// one.
type TokenStore interface {
	IssueHubToken(ctx context.Context, t store.HubToken) (string, error)
	RevokeHubToken(ctx context.Context, runID int64, secret string) error
}

// HubConfig connects agents of one run to the hub. How afm itself is started
// as the hub and as each hook is the caller's to say, since only it knows
// where afm and its store are.
type HubConfig struct {
	RunID  int64
	Tokens TokenStore
	// TokenEnv names the variable the hub and the hooks read the token from.
	TokenEnv string
	// MCPConfig returns the MCP config (for --mcp-config) that starts the
	// hub for an agent holding token.
	MCPConfig func(token string) ([]byte, error)
	// HookCommand returns the shell command the CLI runs for a hook event,
	// for an agent working in root.
	HookCommand func(event, root string) string
	// ToolTimeout is how long the CLI waits for one hub call, such as a
	// run_check of a long test suite; zero leaves the CLI's own default.
	ToolTimeout time.Duration
	// BuilderServers are the operator's own MCP servers, by name, that a
	// pack's builder_tools belong to, each as the operator configured it.
	// A builder's MCP config holds them beside the hub; no other role's
	// does, and --strict-mcp-config still keeps out every other server.
	BuilderServers map[string]json.RawMessage
	// GateServers are the operator's own MCP servers, by name, that a
	// pack's gate_tools belong to: the reviewer, which runs the pack's
	// gate_skill, gets them and no builder's. A pack with no gate_skill
	// has no gate_tools, so its reviewers get none.
	GateServers map[string]json.RawMessage
	// HookLogEnv names the variable a hook finds its turn's failure file
	// in; each failed hook call adds a line to it, which the adapter logs
	// once the turn ends. Empty logs no hook failures.
	HookLogEnv string
	// Log is where failed hook calls are logged; nil logs nothing.
	Log *slog.Logger
	// GrantedEnv names the variable a hook finds the turn's granted shell
	// commands in: the Bash patterns of its --allowedTools, one per line,
	// which the hook holds QA to. Empty passes none.
	GrantedEnv string
}

// Adapter is the Claude Code CLI runtime with the hub: each agent turn gets
// the hub's tools over MCP and afm's hooks, under a token the conductor
// issues for that turn and revokes when its process ends. The CLI itself is
// run as installed; afm only adds flags and files of its own.
type Adapter struct {
	r   *Runner
	cfg HubConfig
}

// NewAdapter returns an adapter running agents with r.
func NewAdapter(r *Runner, cfg HubConfig) (*Adapter, error) {
	switch {
	case r == nil:
		return nil, errors.New("claudecli adapter: a runner is required")
	case cfg.RunID <= 0, cfg.Tokens == nil, cfg.TokenEnv == "", cfg.MCPConfig == nil, cfg.HookCommand == nil:
		return nil, errors.New("claudecli adapter: the run, token store, token variable, MCP config and hook command are all required")
	}
	return &Adapter{r: r, cfg: cfg}, nil
}

// Name is the runtime's name, as sessions record it.
func (a *Adapter) Name() string { return a.r.Name() }

// Capabilities are all of them: the CLI's hooks give the edit guard, mid-turn
// messages and the stop guard, and MCP gives the hub's tools.
func (a *Adapter) Capabilities() []runtime.Capability { return runtime.All() }

// Start runs a new agent's first turn.
func (a *Adapter) Start(ctx context.Context, req Request) (Result, error) {
	return a.turn(ctx, req, false)
}

// Resume runs the next turn of an existing session.
func (a *Adapter) Resume(ctx context.Context, req Request) (Result, error) {
	if req.SessionID == "" {
		return Result{}, errors.New("resume: a session id is required")
	}
	return a.turn(ctx, req, true)
}

// turn runs one turn with the hub. An agent with no identity has no hub and
// runs plainly.
func (a *Adapter) turn(ctx context.Context, req Request, resume bool) (res Result, err error) {
	if req.Agent == (runtime.Agent{}) {
		return a.r.run(ctx, req, resume, nil)
	}
	token, err := a.cfg.Tokens.IssueHubToken(ctx, store.HubToken{
		RunID: a.cfg.RunID, Role: req.Agent.Role, Agent: req.Agent.Name, Ticket: req.Agent.Ticket,
	})
	if err != nil {
		return Result{}, fmt.Errorf("agent %s: %w", req.Agent.Name, err)
	}
	defer func() {
		// Revoked even when the turn was cancelled, so no token outlives its
		// agent's process.
		if rerr := a.cfg.Tokens.RevokeHubToken(context.WithoutCancel(ctx), a.cfg.RunID, token); rerr != nil {
			err = errors.Join(err, fmt.Errorf("agent %s: revoke hub token: %w", req.Agent.Name, rerr))
		}
	}()
	dir, err := os.MkdirTemp("", "afm-agent-")
	if err != nil {
		return Result{}, fmt.Errorf("agent %s: %w", req.Agent.Name, err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	args, err := a.hubArgs(dir, token, req.Dir, a.serversFor(req.Agent.Role))
	if err != nil {
		return Result{}, fmt.Errorf("agent %s: %w", req.Agent.Name, err)
	}
	env := []string{a.cfg.TokenEnv + "=" + token}
	if granted := grantedPatterns(req.Args); a.cfg.GrantedEnv != "" && len(granted) > 0 {
		env = append(env, a.cfg.GrantedEnv+"="+strings.Join(granted, "\n"))
	}
	req.Args = append(append([]string{}, req.Args...), args...)
	if a.cfg.HookLogEnv != "" {
		failures := filepath.Join(dir, hookFailures)
		env = append(env, a.cfg.HookLogEnv+"="+failures)
		// Deferred after the folder's removal, so it runs before it.
		defer a.logHookFailures(failures, req.Agent)
	}
	if a.cfg.ToolTimeout > 0 {
		env = append(env, "MCP_TOOL_TIMEOUT="+strconv.FormatInt(a.cfg.ToolTimeout.Milliseconds(), 10))
	}
	return a.r.run(ctx, req, resume, env)
}

// serversFor are the operator's MCP servers an agent of role gets: a
// builder its pack's builder_tools' servers, the reviewer its gate_tools',
// and every other role none.
func (a *Adapter) serversFor(role string) map[string]json.RawMessage {
	switch role {
	case hub.RoleBuilder:
		return a.cfg.BuilderServers
	case hub.RoleReviewer:
		return a.cfg.GateServers
	}
	return nil
}

// hubArgs writes the turn's MCP config and hook settings into dir, readable
// by the operator only since the MCP config holds the token, and returns the
// flags that load them. --strict-mcp-config keeps the agent to afm's hub
// and servers, the operator's servers its pack tools belong to.
func (a *Adapter) hubArgs(dir, token, root string, servers map[string]json.RawMessage) ([]string, error) {
	mcp, err := a.cfg.MCPConfig(token)
	if err != nil {
		return nil, err
	}
	extra := len(servers) > 0
	if extra {
		if mcp, err = withServers(mcp, servers); err != nil {
			return nil, err
		}
	}
	settings, err := hookSettings(loggedHook(a.cfg.HookCommand, a.cfg.HookLogEnv), root, extra)
	if err != nil {
		return nil, err
	}
	mcpPath, settingsPath := filepath.Join(dir, "mcp.json"), filepath.Join(dir, "settings.json")
	for path, b := range map[string][]byte{mcpPath: mcp, settingsPath: settings} {
		if err := os.WriteFile(path, b, 0o600); err != nil {
			return nil, fmt.Errorf("write %s: %w", filepath.Base(path), err)
		}
	}
	return []string{"--mcp-config", mcpPath, "--strict-mcp-config", "--settings", settingsPath}, nil
}

// withServers adds servers to an MCP config, leaving those it already
// has: afm's hub is never replaced by an operator's server of its name.
func withServers(mcp []byte, servers map[string]json.RawMessage) ([]byte, error) {
	var cfg map[string]map[string]json.RawMessage
	if err := json.Unmarshal(mcp, &cfg); err != nil {
		return nil, fmt.Errorf("read MCP config: %w", err)
	}
	if cfg == nil {
		cfg = map[string]map[string]json.RawMessage{}
	}
	if cfg["mcpServers"] == nil {
		cfg["mcpServers"] = map[string]json.RawMessage{}
	}
	for name, def := range servers {
		if _, ok := cfg["mcpServers"][name]; !ok {
			cfg["mcpServers"][name] = def
		}
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("encode MCP config: %w", err)
	}
	return b, nil
}

type hookEntry struct {
	Type    string `json:"type"`
	Command string `json:"command"`
}

type hookMatcher struct {
	Matcher string      `json:"matcher,omitempty"`
	Hooks   []hookEntry `json:"hooks"`
}

// hookSettings is the --settings file that runs afm's three hooks. The two
// tool hooks run on every tool call: the PreToolUse hook holds a consumer
// paused by a contract change at whatever it calls next, besides checking
// leases on edits. The Stop hook runs at every stop. A shell command that
// fails gets the failure hook instead of PostToolUse, which clears its
// running mark as PostToolUse does, or it would hold the next check.
// failures adds failed MCP calls to that hook, for a builder or the gate
// reviewer given servers of the operator's: one whose service is
// unreachable is told so, and its ticket is held for the operator.
func hookSettings(command func(event, root string) string, root string, failures bool) ([]byte, error) {
	one := func(matcher, event string) []hookMatcher {
		return []hookMatcher{{Matcher: matcher, Hooks: []hookEntry{{Type: "command", Command: command(event, root)}}}}
	}
	failed := "Bash"
	if failures {
		failed += "|mcp__.*"
	}
	hooks := map[string][]hookMatcher{
		"PreToolUse":         one("*", hub.HookPreToolUse),
		"PostToolUse":        one("*", hub.HookPostToolUse),
		"PostToolUseFailure": one(failed, hub.HookPostToolUseFailure),
		"Stop":               one("", hub.HookStop),
	}
	b, err := json.Marshal(struct {
		Hooks map[string][]hookMatcher `json:"hooks"`
		// The CLI otherwise adds a "Co-Authored-By: Claude" trailer to the
		// agent's commits; CLAUDE.md forbids AI attribution, and an agent
		// cannot remove a trailer once committed (history rewrites are refused).
		IncludeCoAuthoredBy bool `json:"includeCoAuthoredBy"`
		// A repo's own settings could turn every hook off, afm's guards with
		// them; these settings outrank the repo's.
		DisableAllHooks bool `json:"disableAllHooks"`
	}{Hooks: hooks, IncludeCoAuthoredBy: false, DisableAllHooks: false})
	if err != nil {
		return nil, fmt.Errorf("encode hook settings: %w", err)
	}
	return b, nil
}
