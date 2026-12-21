package pack

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/DesiPwr/agenticforeman/internal/gatecmd"
	"github.com/DesiPwr/agenticforeman/internal/toolallow"
)

// Build is [build]: what builders get beyond afm's own. BuilderTools are
// the extra tools a builder may call, such as a staging database's query
// tool: read-only MCP tools, each named in full, and narrow Bash patterns.
type Build struct {
	BuilderTools []string
}

// mcpPrefix starts every MCP tool's name, as Claude Code gives it:
// mcp__<server>__<tool>.
const mcpPrefix = "mcp__"

// hubServer is afm's own MCP server, whose tools every builder has.
const hubServer = "afm"

// writeVerbs are words in an MCP tool's name that say it changes
// something, or runs whatever it is given, such as execute_sql,
// push_files or merge_pull_request. A builder tool must only read, and its
// name is all pack check can judge it by, so the list leans wide: a read
// tool it catches can be swapped for another, a write tool it misses
// reaches the builder.
//
// They are one string, as only package github may name push and rebase as
// literals (its one-path test), and here they are only ever refused.
var writeVerbs = strings.Fields(
	// Running what it is given.
	"execute exec run eval shell spawn invoke call trigger start stop restart kill terminate cancel " +
		"schedule dispatch " +
		// Writing data or files.
		"write insert update upsert delete del drop create alter truncate remove put post patch set apply " +
		"mutate modify edit change replace append add save store upload import copy move mv rename mkdir " +
		"touch clear purge destroy reset revert restore archive unarchive close reopen lock unlock enable " +
		"disable install uninstall register unregister migrate " +
		// Changing a repo, a remote or a person's work.
		"commit push merge rebase fork branch tag release publish deploy transfer approve assign unassign " +
		"comment reply review submit send notify invite grant revoke share")

// readBuild reads [build]; no section gives builders afm's tools only.
func readBuild(t table) (Build, error) {
	r := reader{t: t, section: "build"}
	if err := r.only([]string{"builder_tools"}); err != nil {
		return Build{}, err
	}
	tools := r.list("builder_tools")
	if r.err != nil {
		return Build{}, r.err
	}
	for _, tool := range tools {
		if err := checkBuilderTool(tool); err != nil {
			return Build{}, fmt.Errorf("[build] %w", err)
		}
	}
	return Build{BuilderTools: tools}, nil
}

// checkBuilderTool refuses a tool a builder may not be given: anything but
// one MCP tool named in full or one Bash pattern, an MCP tool whose name
// says it writes, and a pattern that could write, run git or run any
// command. A builder already edits files, so what this keeps out is a
// second way to change the world outside its worktree.
func checkBuilderTool(tool string) error {
	t := strings.TrimSpace(tool)
	switch {
	case t == "":
		return errors.New("builder_tools has a blank tool")
	case strings.Contains(t, ","):
		return fmt.Errorf("builder_tools %q: give one tool per entry", tool)
	}
	if p, ok := gatecmd.Pattern(t); ok {
		return checkBuilderPattern(tool, p)
	}
	if strings.Contains(t, " ") {
		return fmt.Errorf("builder_tools %q: give one tool per entry", tool)
	}
	if !strings.HasPrefix(t, mcpPrefix) {
		return fmt.Errorf("builder_tools %q is refused: a builder may be given read-only MCP query tools, "+
			"such as mcp__postgres-stage__query, and narrow Bash patterns, such as Bash(psql --version), only", tool)
	}
	return checkBuilderMCPTool(tool, t)
}

// checkBuilderPattern holds a Bash pattern to what both the review gate's
// and a run's added patterns allow: no write, no git, no shell or wrapper.
func checkBuilderPattern(tool, p string) error {
	if err := gatecmd.CheckPattern(p); err != nil {
		return fmt.Errorf("builder_tools %q is refused: %w", tool, err)
	}
	if err := toolallow.Check(tool); err != nil {
		return fmt.Errorf("builder_tools %q is refused: %w", tool, err)
	}
	return nil
}

// checkBuilderMCPTool refuses a server's every tool, afm's own server,
// and a tool whose name says it writes.
func checkBuilderMCPTool(tool, t string) error {
	server, name := MCPServer(t), mcpToolName(t)
	switch {
	case server == "" || name == "" || strings.Contains(t, "*"):
		return fmt.Errorf("builder_tools %q would give every tool of a server: name one tool, such as mcp__<server>__query", tool)
	case server == hubServer:
		return fmt.Errorf("builder_tools %q is one of afm's own tools, which every builder has", tool)
	}
	for _, w := range nameWords(name) {
		if slices.Contains(writeVerbs, w) {
			return fmt.Errorf("builder_tools %q is refused: its name says it writes or runs what it is given (%s); "+
				"give a tool that only reads, such as a query tool", tool, w)
		}
	}
	return nil
}

// MCPServer is the server an MCP tool such as mcp__postgres-stage__query
// belongs to, or "" when tool is not one MCP tool.
func MCPServer(tool string) string {
	rest, ok := strings.CutPrefix(strings.TrimSpace(tool), mcpPrefix)
	if !ok {
		return ""
	}
	server, _, ok := strings.Cut(rest, "__")
	if !ok {
		return ""
	}
	return server
}

// mcpToolName is the tool's own name, after its server's.
func mcpToolName(tool string) string {
	rest, _ := strings.CutPrefix(tool, mcpPrefix)
	_, name, _ := strings.Cut(rest, "__")
	return name
}

// nameWords splits a tool name into lower-case words at underscores,
// dashes, dots and case changes: executeSql is execute and sql.
func nameWords(name string) []string {
	var words []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			words = append(words, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	for i, r := range name {
		switch {
		case !unicode.IsLetter(r) && !unicode.IsDigit(r):
			flush()
			continue
		case unicode.IsUpper(r) && i > 0:
			flush()
		}
		cur = append(cur, r)
	}
	flush()
	return words
}

// MCPServers are the MCP servers the builder tools belong to, each once,
// in name order: those a builder's session must have.
func (b Build) MCPServers() []string { return ToolServers(b.BuilderTools) }

// ToolServers are the MCP servers tools belong to by their
// mcp__<server>__<tool> names, each once, in name order. Tools of no MCP
// server, such as Bash patterns, name none.
func ToolServers(tools []string) []string {
	var out []string
	for _, t := range tools {
		if s := MCPServer(t); s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return out
}
