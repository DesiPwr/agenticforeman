package app

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// outputKinds are the agent events that make up what a session said and
// did. Its session event is only its name.
var outputKinds = []string{"agent_" + runtime.EventText, "agent_" + runtime.EventToolUse, "agent_" + runtime.EventTurnEnd}

// TicketAgents returns a ticket's agent sessions in a run, oldest first.
func (b *backend) TicketAgents(ctx context.Context, ref api.RunRef, key string) ([]api.AgentSession, error) {
	r, planned, err := b.ticketOrPlanned(ctx, ref, key)
	if err != nil {
		return nil, err
	}
	if planned {
		// No run has started the ticket, so no agent has worked on it.
		return []api.AgentSession{}, nil
	}
	ss, err := b.st.TicketSessions(ctx, r.ID, key)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	running := b.runningBuilder(ctx, r.ID, key)
	out := make([]api.AgentSession, len(ss))
	for i, s := range ss {
		t := s.Tokens
		out[i] = api.AgentSession{Session: s.ID, RunID: s.RunID, Ticket: s.TicketKey, Role: s.Role, Runtime: s.Runtime,
			StartedAt: s.CreatedAt, EndedAt: s.EndedAt, Running: running != "" && s.ID == running && s.Role == "builder", Turns: s.Turns,
			Usage: api.Usage{Ticket: s.TicketKey, Role: s.Role, Turns: s.Turns, InputTokens: t.Input, CacheWriteTokens: t.CacheWrite,
				CacheReadTokens: t.CacheRead, OutputTokens: t.Output, CostUSD: t.CostUSD}}
	}
	return out, nil
}

// runningBuilder is the session of the builder turn the store's builder
// lock records running on the ticket in the run, empty when none runs or
// the lock cannot be read: a turn that ended frees it, so a
// session is never shown running after its turn ended.
func (b *backend) runningBuilder(ctx context.Context, runID int64, key string) string {
	held, err := b.st.GetBuilder(ctx, key)
	if err != nil || held.RunID != runID {
		return ""
	}
	return held.Session
}

// AgentOutput returns a page of a session's text and tool calls, as the
// driver recorded them.
func (b *backend) AgentOutput(ctx context.Context, session string, p api.Page) (api.OutputPage, error) {
	if _, err := b.st.SessionRecorded(ctx, session); err != nil {
		return api.OutputPage{}, apiErr(err)
	}
	p = pageOf(p)
	// One more than asked says whether there is another page.
	evs, err := b.st.SessionEvents(ctx, session, p.After, p.Limit+1, outputKinds...)
	if err != nil {
		return api.OutputPage{}, err //nolint:wrapcheck // store errors say what failed
	}
	out := api.OutputPage{Session: session, Items: []api.OutputItem{}, Next: p.After, More: len(evs) > p.Limit}
	for _, e := range evs[:min(len(evs), p.Limit)] {
		var ev runtime.Event
		if err := json.Unmarshal([]byte(e.Body), &ev); err != nil {
			return api.OutputPage{}, fmt.Errorf("read event %d: %w", e.ID, err)
		}
		out.Items = append(out.Items, api.OutputItem{ID: e.ID, Kind: strings.TrimPrefix(e.Kind, "agent_"), Text: ev.Text, Tool: ev.Tool,
			Input: ev.Input, IsError: ev.IsError, At: e.CreatedAt})
		out.Next = e.ID
	}
	return out, nil
}

// RunLog returns a page of the server's log lines about a run that pass f.
func (b *backend) RunLog(ctx context.Context, ref api.RunRef, p api.Page, f api.LogFilter) (api.LogPage, error) {
	r, err := b.run(ctx, ref)
	if err != nil {
		return api.LogPage{}, err
	}
	p = pageOf(p)
	lines, err := b.st.ListLogs(ctx, r.ID, logFilter(f), p.After, p.Limit+1)
	if err != nil {
		return api.LogPage{}, err //nolint:wrapcheck // store errors say what failed
	}
	out := api.LogPage{RunID: r.ID, Lines: []api.LogLine{}, Next: p.After, More: len(lines) > p.Limit}
	for _, l := range lines[:min(len(lines), p.Limit)] {
		var attrs map[string]string
		if err := json.Unmarshal([]byte(l.Attrs), &attrs); err != nil {
			return api.LogPage{}, fmt.Errorf("read log line %d: %w", l.ID, err)
		}
		out.Lines = append(out.Lines, api.LogLine{ID: l.ID, RunID: l.RunID, Level: l.Level, Time: l.CreatedAt, Message: l.Message, Attrs: attrs})
		out.Next = l.ID
	}
	return out, nil
}

// logFilter is f for the store: its level and every louder one, since a
// person asking for warnings wants errors too.
func logFilter(f api.LogFilter) store.LogFilter {
	out := store.LogFilter{Ticket: f.Ticket}
	if i := slices.Index(api.LogLevels, f.Level); i >= 0 {
		out.Levels = api.LogLevels[i:]
	}
	return out
}

func pageOf(p api.Page) api.Page {
	if p.Limit <= 0 || p.Limit > api.MaxPageLimit {
		p.Limit = api.DefaultPageLimit
	}
	return p
}

// toLogLine is a store log line for run's record.
func toLogLine(runID int64, level, msg string, attrs map[string]string) store.LogLine {
	b, err := json.Marshal(attrs)
	if err != nil {
		b = []byte("{}")
	}
	return store.LogLine{RunID: runID, Level: level, Message: msg, Attrs: string(b)}
}
