package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// EventToolUnreachable records a builder's tool that could not reach its
// service, such as a staging database behind a VPN that is off. Its
// subject is the ticket, so the ticket's stall can name the tool.
const EventToolUnreachable = "tool_unreachable"

// UnreachableBody is a tool_unreachable event's body. Server is the MCP
// server the tool belongs to, which the operator turns back on.
type UnreachableBody struct {
	Agent  string `json:"agent"`
	Ticket string `json:"ticket,omitempty"`
	Tool   string `json:"tool"`
	Server string `json:"server,omitempty"`
	Error  string `json:"error"`
}

// ToolServer is the MCP server an mcp__<server>__<tool> tool belongs to,
// empty for any other tool.
func ToolServer(tool string) string {
	rest, ok := strings.CutPrefix(tool, "mcp__")
	if !ok {
		return ""
	}
	server, _, ok := strings.Cut(rest, "__")
	if !ok {
		return ""
	}
	return server
}

// unreachableSigns are what a failed connection says, in lower case: a
// refused or reset connection, a host or network that cannot be reached, a
// name that does not resolve, or a connect that timed out. A bare
// "timeout" is not one, as a query's own rows may name a timeout setting.
var unreachableSigns = []string{
	"econnrefused", "connection refused", "econnreset", "connection reset", "etimedout", "connection timed out",
	"connect timeout", "timeout expired", "no route to host", "network is unreachable", "host is unreachable",
	"host is down", "ehostunreach", "enetunreach", "enotfound", "getaddrinfo", "could not connect",
	"failed to connect", "unable to connect", "could not translate host name", "name or service not known",
	"no such host", "i/o timeout",
	// The CLI's own word for a server it could not start or lost.
	"is not connected",
}

// errorOpening is how a response that is itself an error begins, in lower
// case, besides opening with one of unreachableSigns. A listing's heading,
// such as "failed jobs" or "error logs", is not one.
var errorOpening = regexp.MustCompile(`^(?:[\w.]*error(?::| [a-z]+ing\b)|(?:[\w.-]+ ){0,2}connection (?:error|failed|failure):|` +
	`fatal:|psql:|failed to |mcp error |mcp server |connect e[a-z]+|connection to |dial |read tcp |write tcp |request to )`)

// maxResponseScan caps how much of a call that did not fail is read for a
// connection error: a server reporting one says little else.
const maxResponseScan = 2 << 10

// toolUnreachable says whether a builder's or the gate reviewer's own MCP
// tool call, failed or not, reports that its service is unreachable, and
// the error it gave. afm's own tools are never this: the hub is local.
func (s *Server) toolUnreachable(in HookInput) (string, bool) {
	if (s.id.Role != RoleBuilder && s.id.Role != RoleReviewer) || !strings.HasPrefix(in.ToolName, "mcp__") || strings.HasPrefix(in.ToolName, ToolPrefix) {
		return "", false
	}
	text := in.Error
	if text == "" && len(in.ToolResponse) <= maxResponseScan {
		text = errorResponse(in.ToolResponse)
	}
	lower := strings.ToLower(text)
	for _, sign := range unreachableSigns {
		if strings.Contains(lower, sign) {
			return firstLine(text), true
		}
	}
	return "", false
}

// errorResponse is the text of a response that is itself an error, empty
// for one that returned data. An error has the MCP error flag, is an
// object holding only an error, or is text that opens as an error does, of
// which only the first line counts: the lines below may be data.
func errorResponse(raw json.RawMessage) string {
	var result struct {
		IsError bool            `json:"isError"`
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(raw, &result); err == nil && result.IsError {
		return responseText(result.Content)
	}
	text := responseText(raw)
	trimmed := strings.TrimSpace(text)
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &object); err == nil {
		if _, ok := object["error"]; ok && len(object) == 1 {
			return text
		}
		return ""
	}
	first := firstLine(trimmed)
	lower := strings.ToLower(first)
	opens := func(sign string) bool { return strings.HasPrefix(lower, sign) }
	if errorOpening.MatchString(lower) || slices.ContainsFunc(unreachableSigns, opens) {
		return first
	}
	return ""
}

// responseText is a tool response's text: its text blocks, or the
// response itself when it is a string or anything else.
func responseText(raw json.RawMessage) string {
	var blocks []struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &blocks); err == nil {
		var b strings.Builder
		for _, bl := range blocks {
			b.WriteString(bl.Text + "\n")
		}
		return b.String()
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	return string(raw)
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}

// unreachableNote records an unreachable tool for the ticket, which afm
// holds for the operator to turn its server back on, and returns what the
// agent is told: that retrying will not help, and how to end. A builder
// reports blocked naming the tool if the ticket needs it; the gate
// reviewer reports what needed it as not run.
func (s *Server) unreachableNote(ctx context.Context, tool, msg string) string {
	server := ToolServer(tool)
	note := fmt.Sprintf("afm: %s is unreachable: it could not reach its service (%s), "+
		"for example because a VPN or the %s MCP server is off. Retrying will not help: afm holds the ticket "+
		"and asks its operator to turn them on, then retries it. ", tool, msg, server)
	if s.id.Role == RoleReviewer {
		note += fmt.Sprintf("Do not work around it with another server or tool. Finish the review, reporting what needed %s "+
			"as not run, saying %s is unreachable.", tool, server)
	} else {
		note += fmt.Sprintf("If the ticket needs it, end your turn now with your afm-report block, status blocked, "+
			"saying %s is unreachable and what you needed from it.", tool)
	}
	body := UnreachableBody{Agent: s.id.Agent, Ticket: s.id.Ticket, Tool: tool, Server: server, Error: msg}
	if err := s.appendEvent(ctx, EventToolUnreachable, s.id.Ticket, body); err != nil {
		note += " (afm could not record this: " + err.Error() + ")"
	}
	return note
}

// toolFailed answers a failed MCP call: a builder's tool whose service is
// unreachable is told so; any other failure the agent reads as it is.
func (s *Server) toolFailed(ctx context.Context, in HookInput) HookOutput {
	msg, ok := s.toolUnreachable(in)
	if !ok {
		return HookOutput{}
	}
	return HookOutput{Specific: &hookSpecific{HookEventName: "PostToolUseFailure", AdditionalContext: s.unreachableNote(ctx, in.ToolName, msg)}}
}
