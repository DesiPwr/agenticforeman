package claudecli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
)

// event is the part of one stream-json line afm reads. Error is raw because
// its shape is only known on assistant events.
type event struct {
	Type      string          `json:"type"`
	Subtype   string          `json:"subtype"`
	SessionID string          `json:"session_id"`
	Error     json.RawMessage `json:"error"`
	IsError   bool            `json:"is_error"`
	Result    string          `json:"result"`
	Message   *message        `json:"message"`
	CostUSD   float64         `json:"total_cost_usd"`
	Usage     *struct {
		Input      int64 `json:"input_tokens"`
		CacheWrite int64 `json:"cache_creation_input_tokens"`
		CacheRead  int64 `json:"cache_read_input_tokens"`
		Output     int64 `json:"output_tokens"`
	} `json:"usage"`
	RateLimitInfo *struct {
		Status         string `json:"status"`
		UnifiedWindows map[string]struct {
			Used     float64 `json:"utilization"`
			ResetsAt int64   `json:"resetsAt"`
		} `json:"unifiedWindows"`
	} `json:"rate_limit_info"`
}

// message is an assistant message: its text and tool calls.
type message struct {
	Content []struct {
		Type      string          `json:"type"`
		Text      string          `json:"text"`
		ID        string          `json:"id"`
		Name      string          `json:"name"`
		Input     json.RawMessage `json:"input"`
		ToolUseID string          `json:"tool_use_id"`
		// Result and IsError are a tool_result's content and whether it
		// failed.
		Result  json.RawMessage `json:"content"`
		IsError bool            `json:"is_error"`
	} `json:"content"`
}

// toolWatcher hears each tool call start and end. *turnClock is one.
type toolWatcher interface {
	toolStarted(id, name string, input json.RawMessage)
	toolEnded(id string)
}

// streamOutcome is what a turn's stream said, read to the end.
type streamOutcome struct {
	sessionID  string
	text       string
	gotResult  bool
	isError    bool
	authFailed bool
	rejected   bool
	windows    usageWindows
	tokens     runtime.Tokens
	// toolNames are the tools of the turn's calls by call id, so a refused
	// call's result can name its tool.
	toolNames map[string]string
}

// readStream reads stream-json lines until EOF, calling onEvent (if set) with
// each event afm reports, and tools (if set) with each tool call's start and
// end. Lines that are not JSON are skipped: the stream is the CLI's, and one
// odd line must not lose the result.
func readStream(r io.Reader, onEvent func(runtime.Event), tools toolWatcher) streamOutcome {
	out := streamOutcome{windows: usageWindows{}}
	if onEvent == nil {
		onEvent = func(runtime.Event) {}
	}
	br := bufio.NewReader(r)
	for {
		line, err := br.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			out.apply(line, onEvent, tools)
		}
		if err != nil {
			return out
		}
	}
}

func (o *streamOutcome) apply(line []byte, onEvent func(runtime.Event), tools toolWatcher) {
	var ev event
	if json.Unmarshal(line, &ev) != nil {
		return
	}
	if ev.SessionID != "" {
		o.sessionID = ev.SessionID
	}
	switch ev.Type {
	case "system":
		if ev.Subtype == "init" {
			onEvent(runtime.Event{Kind: runtime.EventSession, SessionID: ev.SessionID})
		}
	case "assistant":
		if string(ev.Error) == `"authentication_failed"` {
			o.authFailed = true
		}
		reportMessage(ev.Message, onEvent)
		watchTools(ev.Message, tools, false)
		o.nameTools(ev.Message)
	case "user":
		watchTools(ev.Message, tools, true)
		o.reportDenied(ev.Message, onEvent)
	case "rate_limit_event":
		o.usage(ev)
	case "result":
		o.gotResult = true
		o.isError = ev.IsError
		o.text = ev.Result
		o.tokens = ev.tokens()
		onEvent(runtime.Event{Kind: runtime.EventTurnEnd, SessionID: ev.SessionID, Text: ev.Result, IsError: ev.IsError})
	}
}

// tokens is what a result event says the turn used. The CLI's usage and cost
// cover the whole turn, so one result is the turn's total.
func (ev event) tokens() runtime.Tokens {
	t := runtime.Tokens{CostUSD: ev.CostUSD}
	if u := ev.Usage; u != nil {
		t.Input, t.CacheWrite, t.CacheRead, t.Output = u.Input, u.CacheWrite, u.CacheRead, u.Output
	}
	return t
}

func reportMessage(m *message, onEvent func(runtime.Event)) {
	if m == nil {
		return
	}
	for _, c := range m.Content {
		switch c.Type {
		case "text":
			onEvent(runtime.Event{Kind: runtime.EventText, Text: c.Text})
		case "tool_use":
			onEvent(runtime.Event{Kind: runtime.EventToolUse, Tool: c.Name, Input: c.Input})
		}
	}
}

// watchTools tells tools of the tool calls an assistant message makes, or
// of the results a user message carries back.
func watchTools(m *message, tools toolWatcher, results bool) {
	if m == nil || tools == nil {
		return
	}
	for _, c := range m.Content {
		switch {
		case !results && c.Type == "tool_use":
			tools.toolStarted(c.ID, c.Name, c.Input)
		case results && c.Type == "tool_result":
			tools.toolEnded(c.ToolUseID)
		}
	}
}

// notGranted is what the CLI says, after the tool's name, of a call it
// refuses because the turn's allowed tools do not name the tool.
const notGranted = ", but you haven't granted it yet"

// notGrantedLead comes before the tool's name in that refusal.
const notGrantedLead = "requested permissions to use "

// nameTools keeps the tool of each call in m, by call id.
func (o *streamOutcome) nameTools(m *message) {
	if m == nil {
		return
	}
	for _, c := range m.Content {
		if c.Type == "tool_use" && c.ID != "" {
			if o.toolNames == nil {
				o.toolNames = map[string]string{}
			}
			o.toolNames[c.ID] = c.Name
		}
	}
}

// reportDenied reports each failed tool result in m that the CLI refused
// as not granted, naming the tool: afm then says it was not granted rather
// than leave the agent's account to read as its service being down
// . A result that did not fail is never one, whatever it says.
func (o *streamOutcome) reportDenied(m *message, onEvent func(runtime.Event)) {
	if m == nil {
		return
	}
	for _, c := range m.Content {
		if c.Type != "tool_result" || !c.IsError {
			continue
		}
		text := strings.TrimSpace(resultText(c.Result))
		if !strings.Contains(text, notGranted) {
			continue
		}
		tool := o.toolNames[c.ToolUseID]
		if tool == "" {
			tool = deniedTool(text)
		}
		onEvent(runtime.Event{Kind: runtime.EventToolDenied, Tool: tool, Text: text})
	}
}

// deniedTool is the tool a not-granted refusal names, empty when it names
// none.
func deniedTool(text string) string {
	_, rest, ok := strings.Cut(text, notGrantedLead)
	if !ok {
		return ""
	}
	tool, _, _ := strings.Cut(rest, notGranted)
	return strings.TrimSpace(tool)
}

// resultText is a tool result's text: the string it is, or its text
// blocks joined.
func resultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	parts := make([]string, 0, len(blocks))
	for _, b := range blocks {
		parts = append(parts, b.Text)
	}
	return strings.Join(parts, "\n")
}

func (o *streamOutcome) usage(ev event) {
	if ev.RateLimitInfo == nil {
		return
	}
	if ev.RateLimitInfo.Status == "rejected" {
		o.rejected = true
	}
	for name, w := range ev.RateLimitInfo.UnifiedWindows {
		o.windows[name] = window{used: w.Used, resetsAt: time.Unix(w.ResetsAt, 0)}
	}
}
