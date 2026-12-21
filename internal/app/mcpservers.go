package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/claudecli"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
)

// mcpConfigFile is the operator's Claude Code config, which holds the MCP
// servers they added for every project and for each one.
const mcpConfigFile = ".claude.json"

type mcpServers struct {
	MCPServers map[string]json.RawMessage `json:"mcpServers"`
}

// operatorMCPServers finds the operator's own MCP servers by name, as Claude
// Code would load them in repo: the repo's own (local scope), then the
// repo's .mcp.json (project scope), then the operator's every-project ones
// (user scope). It returns each found server's definition as written and
// the names found nowhere. Only the servers named are read out, and only
// to hand to the CLI in a builder's own MCP config: afm never logs or
// keeps them, as a server's settings may hold its own secrets.
func operatorMCPServers(getenv func(string) string, home, repo string, names []string) (map[string]json.RawMessage, []string, error) {
	if len(names) == 0 {
		return nil, nil, nil
	}
	dir := getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		dir = home
	}
	var user struct {
		mcpServers
		Projects map[string]mcpServers `json:"projects"`
	}
	if err := readJSON(filepath.Join(dir, mcpConfigFile), &user); err != nil {
		return nil, nil, err
	}
	var project mcpServers
	if err := readJSON(filepath.Join(repo, ".mcp.json"), &project); err != nil {
		return nil, nil, err
	}
	abs, err := filepath.Abs(repo)
	if err != nil {
		return nil, nil, fmt.Errorf("repo path %s: %w", repo, err)
	}
	scopes := []map[string]json.RawMessage{user.Projects[abs].MCPServers, project.MCPServers, user.MCPServers}
	found := map[string]json.RawMessage{}
	var missing []string
	for _, name := range names {
		i := slices.IndexFunc(scopes, func(s map[string]json.RawMessage) bool { return s[name] != nil })
		if i < 0 {
			missing = append(missing, name)
			continue
		}
		found[name] = scopes[i][name]
	}
	return found, missing, nil
}

// runServers are the operator's MCP servers a run's agents get: its
// builders those the pack's builder_tools belong to, its gate reviewer
// those its gate_tools belong to; missing are the servers either names
// that the operator has not added.
type runServers struct {
	builder, gate map[string]json.RawMessage
	missing       []scheduler.MissingServer
}

// packServers finds the operator's MCP servers for the run's builders and
// its gate reviewer. A server the operator has not added is not fatal: it
// is put to the operator at run start, and its tools fail in the agent
// meanwhile. A pack with no gate_skill gives the reviewer none.
func packServers(getenv func(string) string, home string, o cli.RunOptions) (runServers, error) {
	var out runServers
	var err error
	out.builder, err = settingServers(getenv, home, o.Repo, "builder_tools", o.BuilderTools, &out.missing)
	if err != nil || o.GateSkill == "" {
		return out, err
	}
	out.gate, err = settingServers(getenv, home, o.Repo, "gate_tools", o.GateTools, &out.missing)
	return out, err
}

// settingServers are the operator's servers the tools of one pack setting
// belong to, adding those not found to missing.
func settingServers(getenv func(string) string, home, repo, setting string, tools []string,
	missing *[]scheduler.MissingServer) (map[string]json.RawMessage, error) {
	names := pack.ToolServers(tools)
	if len(names) == 0 {
		return nil, nil
	}
	found, absent, err := operatorMCPServers(getenv, home, repo, names)
	if err != nil {
		return nil, fmt.Errorf("find the operator's MCP servers for %s: %w", setting, err)
	}
	for _, name := range absent {
		*missing = append(*missing, scheduler.MissingServer{Server: name, Setting: setting})
	}
	return found, nil
}

// runPackServers is packServers for the operator running afm, each missing
// server warned of in the log as well.
func runPackServers(o cli.RunOptions, log *slog.Logger) (runServers, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return runServers{}, fmt.Errorf("find the operator's MCP servers: %w", err)
	}
	s, err := packServers(os.Getenv, home, o)
	if err != nil {
		return runServers{}, err
	}
	for _, m := range s.missing {
		if log != nil {
			log.Warn("the pack needs an MCP server the operator has not added; add it with claude mcp add",
				"server", m.Server, "setting", m.Setting, "repo", o.Repo)
		}
	}
	return s, nil
}

// runMissingServers are the MCP servers the pack names that the operator
// has not added for the run's repo or any of its lanes, each once, for the
// run to put to them at its start. One that cannot be read is logged: the
// agents' own setup has already said why.
func runMissingServers(o cli.RunOptions, lanes []cli.RunOptions, log *slog.Logger) []scheduler.MissingServer {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	repos := []cli.RunOptions{o}
	for _, lo := range lanes {
		repos = append(repos, withRunSettings(o, lo))
	}
	var lists [][]scheduler.MissingServer
	for _, ro := range repos {
		s, err := packServers(os.Getenv, home, ro)
		if err != nil {
			if log != nil {
				log.Warn("find the MCP servers the pack names", "repo", ro.Repo, "err", err)
			}
			continue
		}
		lists = append(lists, s.missing)
	}
	return mergeMissing(lists...)
}

// mcpProbe probes the operator's MCP servers as Claude Code finds them in
// the run's repo.
type mcpProbe struct {
	runner *claudecli.Runner
	dir    string
}

func (p mcpProbe) ProbeMCP(ctx context.Context, server string) error {
	return p.runner.ProbeMCP(ctx, p.dir, server) //nolint:wrapcheck // its errors name the server
}

// mergeMissing is every missing server of a run's repos, each once.
func mergeMissing(lists ...[]scheduler.MissingServer) []scheduler.MissingServer {
	var out []scheduler.MissingServer
	for _, l := range lists {
		for _, m := range l {
			if !slices.Contains(out, m) {
				out = append(out, m)
			}
		}
	}
	return out
}

// readJSON reads path into v; a file that does not exist leaves v as it is.
func readJSON(path string, v any) error {
	b, err := os.ReadFile(path) //nolint:gosec // the operator's own config
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	return nil
}
