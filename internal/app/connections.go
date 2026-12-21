package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/claudecli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// probeLimit bounds one connection's check, so one that hangs shows as
// down instead of holding up the rest.
const probeLimit = 20 * time.Second

// connProbes check each connection, nil when it answers. Tests fake them;
// a nil one is checked for real.
type connProbes struct {
	Tracker func(ctx context.Context, p pack.Pack) error
	GitHub  func(ctx context.Context) error
	Claude  func(ctx context.Context) error
	MCP     func(ctx context.Context, dir, server string) error
	// ClaudeDir holds the operator's Claude Code config, which says the
	// folders Claude trusts; empty is $CLAUDE_CONFIG_DIR, else home.
	ClaudeDir string
}

// Connections checks, at once, everything afm's work reaches: the pack's
// tracker, GitHub, each MCP server the pack's builder and gate tools name,
// and the operator's Claude session.
func (b *backend) Connections(ctx context.Context) ([]api.Connection, error) {
	p, pr := b.cfg.Pack, b.probes()
	dir := b.probeDir(ctx)
	checks := []connCheck{
		{c: api.Connection{Name: "tracker", Kind: api.ConnTracker, Label: trackerLabel(p), Fix: trackerFix(p)},
			probe: trackerCheck(p, pr)},
		{c: api.Connection{Name: "github", Kind: api.ConnCodeHost, Label: "GitHub",
			Fix: "Run gh auth login in a terminal, as the account that opens afm's pull requests."}, probe: pr.GitHub},
	}
	for _, s := range packMCPServers(p) {
		checks = append(checks, connCheck{
			c: api.Connection{Name: "mcp:" + s, Kind: api.ConnMCP, Label: "MCP server " + s,
				Fix: fmt.Sprintf("Turn your VPN on if %s needs it, and start the server; claude mcp get %s should say it is connected.", s, s)},
			probe: func(ctx context.Context) error { return pr.MCP(ctx, dir, s) },
		})
	}
	checks = append(checks, connCheck{
		c: api.Connection{Name: "claude", Kind: api.ConnClaude, Label: "Your Claude session",
			Fix: "Run claude in a terminal and log in with /login. afm runs agents on your own login and never reads it."},
		probe: pr.Claude,
	})
	out := make([]api.Connection, len(checks))
	var wg sync.WaitGroup
	for i, c := range checks {
		wg.Go(func() { out[i] = c.run(ctx, b.now) })
	}
	wg.Wait()
	return out, nil
}

// connCheck is one connection and how to check it.
type connCheck struct {
	c     api.Connection
	probe func(ctx context.Context) error
}

func (c connCheck) run(ctx context.Context, now func() time.Time) api.Connection {
	ctx, cancel := context.WithTimeout(ctx, probeLimit)
	defer cancel()
	out := c.c
	err := c.probe(ctx)
	out.CheckedAt, out.State = now(), api.ConnUp
	if err != nil {
		out.State, out.Detail = api.ConnDown, firstLine(err.Error())
		return out
	}
	out.Fix = ""
	return out
}

// packMCPServers are the MCP servers the pack's builder and gate tools
// name, each once, by name.
func packMCPServers(p pack.Pack) []string {
	names := append(pack.ToolServers(p.Build.BuilderTools), pack.ToolServers(p.Review.GateTools)...)
	slices.Sort(names)
	return slices.Compact(names)
}

func trackerLabel(p pack.Pack) string {
	if p.Tracker.Kind == "" {
		return "Tracker"
	}
	return "Tracker (" + p.Tracker.Kind + ")"
}

func trackerFix(p pack.Pack) string {
	switch {
	case p.Tracker.Kind == pack.KindLinear:
		return "Check LINEAR_API_KEY in the server's environment file, and that Linear answers."
	case p.Tracker.Kind == pack.KindGitHub && p.Tracker.Repo == "":
		return "Run gh auth login in a terminal, as the account whose repositories hold the tickets."
	}
	return "Check the pack's [tracker] settings with afm pack check, and that the tracker answers."
}

// trackerCheck is how the tracker's connection is checked: by one cheap
// call to it (trackerProbe), or, for the GitHub issues of a server with no
// pack, which are each kept project's own, by gh's login, as no one
// repository holds them.
func trackerCheck(p pack.Pack, pr connProbes) func(ctx context.Context) error {
	if p.Tracker.Kind == pack.KindGitHub && p.Tracker.Repo == "" {
		return pr.GitHub
	}
	return func(ctx context.Context) error { return pr.Tracker(ctx, p) }
}

// probeDir is where an MCP server is looked for: a folder Claude trusts,
// preferring a kept project's clone, as Claude Code finds a repo's own
// servers there, then home (trustedProbeDir).
func (b *backend) probeDir(ctx context.Context) string {
	var candidates []string
	if ps, err := b.Projects(ctx); err == nil {
		for _, p := range ps {
			if p.Options.Repo != "" {
				candidates = append(candidates, p.Options.Repo)
			}
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	candidates = append(candidates, home)
	config := b.cfg.Probes.ClaudeDir
	if config == "" {
		config = cmp.Or(os.Getenv("CLAUDE_CONFIG_DIR"), home)
	}
	return trustedProbeDir(candidates, trustedFolders(config))
}

// probes are the configured probes, each missing one the real check.
func (b *backend) probes() connProbes {
	pr := b.cfg.Probes
	if pr.Tracker == nil {
		pr.Tracker = b.trackerProbe
	}
	if pr.GitHub == nil {
		pr.GitHub = func(ctx context.Context) error { return command(ctx, "gh", "auth", "status") }
	}
	if pr.Claude == nil {
		pr.Claude = func(ctx context.Context) error { return command(ctx, "claude", "auth", "status") }
	}
	if pr.MCP == nil {
		pr.MCP = mcpProbeAt
	}
	return pr
}

// trackerPinger is a tracker whose statuses are its own settings, not
// asked of it, so it proves it answers some other cheap way.
type trackerPinger interface {
	Ping(ctx context.Context) error
}

// trackerProbe makes one cheap call to the tracker that proves it answers:
// its Ping, else the pack's team's statuses. Listing the ready tickets would
// too, but its time grows with the backlog, so a large one would show a
// live tracker down.
func (b *backend) trackerProbe(ctx context.Context, p pack.Pack) error {
	if b.cfg.Ready == nil {
		return errors.New("this server opens no tracker")
	}
	rl, err := b.cfg.Ready(p)
	if err != nil {
		return fmt.Errorf("open the tracker: %w", err)
	}
	switch tr := rl.(type) {
	case trackerPinger:
		err = tr.Ping(ctx)
	case tracker.StatusLister:
		_, err = tr.Statuses(ctx, p.Tracker.Team)
	default:
		return errors.New("the tracker has no cheap call to check its connection with")
	}
	if err != nil {
		return fmt.Errorf("read the tracker: %w", err)
	}
	return nil
}

// command runs a CLI's own status check; its output is thrown away but for
// the last of it on failure, as it may name an account.
func command(ctx context.Context, name string, args ...string) error {
	//nolint:gosec // G204: afm's own fixed status commands (gh, claude), not operator input.
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, lastLine(string(out)))
	}
	return nil
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// mcpProbeAt asks the Claude Code CLI whether server connects in dir.
func mcpProbeAt(ctx context.Context, dir, server string) error {
	r, err := claudecli.New(claudecli.Config{TimeCap: probeLimit, UsageMax: 1})
	if err != nil {
		return fmt.Errorf("start the Claude CLI: %w", err)
	}
	return r.ProbeMCP(ctx, dir, server) //nolint:wrapcheck // its errors name the server
}
