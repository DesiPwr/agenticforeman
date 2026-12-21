package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// mine returns the run's messages that fetch finds for the agent and for its
// role, oldest first.
func (s *Server) mine(ctx context.Context, fetch func(context.Context, int64, string) ([]store.Message, error)) ([]store.Message, error) {
	var all []store.Message
	for _, to := range []string{s.id.Agent, s.id.Role} {
		ms, err := fetch(ctx, s.id.RunID, to)
		if err != nil {
			return nil, err
		}
		all = append(all, ms...)
	}
	slices.SortFunc(all, func(a, b store.Message) int { return cmp.Compare(a.ID, b.ID) })
	return all, nil
}

// OpenBlocking returns the agent's blocking messages it has not acknowledged.
func (s *Server) OpenBlocking(ctx context.Context) ([]store.Message, error) {
	all, err := s.mine(ctx, s.st.Inbox)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(m store.Message) bool { return m.Kind != store.KindBlocking }), nil
}

type deliveryBody struct {
	Agent    string  `json:"agent"`
	Ticket   string  `json:"ticket,omitempty"`
	Messages []int64 `json:"messages"`
	Text     string  `json:"text"`
}

// Deliver hands the agent its messages no hook has delivered yet, and returns
// the text to put in front of it, or "" when there are none. Info and
// questions count as read once delivered; a blocking message stays open until
// the agent acknowledges it. Each delivery is written to the event log,
// because the text never shows in the agent's own stream.
func (s *Server) Deliver(ctx context.Context) (string, error) {
	ms, err := s.mine(ctx, s.st.Undelivered)
	if err != nil || len(ms) == 0 {
		return "", err
	}
	ids := make([]int64, len(ms))
	for i, m := range ms {
		ids[i] = m.ID
		if err := s.st.MarkDelivered(ctx, s.id.RunID, m.ID); err != nil {
			return "", err //nolint:wrapcheck // store errors say what failed
		}
		if m.Kind == store.KindBlocking {
			continue
		}
		if err := s.st.MarkRead(ctx, s.id.RunID, m.ID); err != nil {
			return "", err //nolint:wrapcheck // as above
		}
	}
	text := deliveryText(ms)
	if err := s.appendEvent(ctx, EventDelivered, s.id.Agent, deliveryBody{Agent: s.id.Agent, Ticket: s.id.Ticket, Messages: ids, Text: text}); err != nil {
		return "", err
	}
	return text, nil
}

func deliveryText(ms []store.Message) string {
	var b strings.Builder
	b.WriteString("New messages from afm's hub:\n")
	blocking := false
	for _, m := range ms {
		fmt.Fprintf(&b, "- message %d, %s, from %s: %s\n", m.ID, m.Kind, m.From, m.Body)
		blocking = blocking || m.Kind == store.KindBlocking
	}
	if blocking {
		b.WriteString("Act on each blocking message now, then acknowledge it with the hub's ack tool (its message id). " +
			"You cannot end your turn while one is open.\n")
	}
	return b.String()
}

// postToolUse delivers the agent's unread messages, and tells a builder
// whose tool answered that its service is unreachable.
func (s *Server) postToolUse(ctx context.Context, in HookInput) (HookOutput, error) {
	text, err := s.Deliver(ctx)
	if err != nil {
		return HookOutput{}, err
	}
	if msg, ok := s.toolUnreachable(in); ok {
		text = strings.TrimPrefix(text+"\n"+s.unreachableNote(ctx, in.ToolName, msg), "\n")
	}
	if text == "" {
		return HookOutput{}, nil
	}
	return HookOutput{Specific: &hookSpecific{HookEventName: "PostToolUse", AdditionalContext: text}}, nil
}

type stopBody struct {
	Agent    string        `json:"agent"`
	Ticket   string        `json:"ticket,omitempty"`
	Blocks   int           `json:"blocks"`
	Messages []openMessage `json:"messages,omitempty"`
}

type openMessage struct {
	ID   int64  `json:"id"`
	From string `json:"from"`
	Body string `json:"body"`
}

// stop holds the agent while it has an open blocking message, at most
// MaxStopBlocks times in a row. The next stop is let through and recorded as
// giving up, with the messages, for the conductor to stall the ticket.
func (s *Server) stop(ctx context.Context) (HookOutput, error) {
	open, err := s.OpenBlocking(ctx)
	if err != nil {
		return HookOutput{}, err
	}
	streak, err := s.stopStreak(ctx)
	if err != nil {
		return HookOutput{}, err
	}
	body := stopBody{Agent: s.id.Agent, Ticket: s.id.Ticket, Blocks: streak}
	for _, m := range open {
		body.Messages = append(body.Messages, openMessage{ID: m.ID, From: m.From, Body: m.Body})
	}
	switch {
	case len(open) == 0:
		return HookOutput{}, s.appendEvent(ctx, EventStopAllowed, s.id.Agent, body)
	case streak >= MaxStopBlocks:
		return HookOutput{}, s.appendEvent(ctx, EventStopGaveUp, s.id.Agent, body)
	}
	body.Blocks++
	if err := s.appendEvent(ctx, EventStopBlocked, s.id.Agent, body); err != nil {
		return HookOutput{}, err
	}
	return HookOutput{Decision: "block", Reason: StopReason(open)}, nil
}

// StopReason is what an agent is told when it may not finish because of open
// blocking messages.
func StopReason(open []store.Message) string {
	var b strings.Builder
	b.WriteString("You cannot finish yet: you have an open blocking message.\n")
	for _, m := range open {
		fmt.Fprintf(&b, "- message %d from %s: %s\n", m.ID, m.From, m.Body)
	}
	b.WriteString("Act on it, then acknowledge it with the hub's ack tool (its message id) before you finish.")
	return b.String()
}

// stopStreak counts the agent's Stop hook blocks since it was last let stop.
// It reads only this agent's Stop hook events: every tool call is an event,
// so the whole run's log grows far faster than these.
func (s *Server) stopStreak(ctx context.Context) (int, error) {
	evs, err := s.st.ListSubjectEvents(ctx, s.id.RunID, s.id.Agent, EventStopBlocked, EventStopAllowed, EventStopGaveUp)
	if err != nil {
		return 0, err //nolint:wrapcheck // store errors say what failed
	}
	n := 0
	for _, e := range evs {
		switch e.Kind {
		case EventStopBlocked:
			n++
		case EventStopAllowed, EventStopGaveUp:
			n = 0
		}
	}
	return n, nil
}

// GaveUp reports whether, after the event with ID afterID, the Stop hook let
// the agent stop with a blocking message still open, and returns the
// messages it gave up on.
func (s *Server) GaveUp(ctx context.Context, afterID int64) (string, bool, error) {
	evs, err := s.st.ListEvents(ctx, s.id.RunID, afterID)
	if err != nil {
		return "", false, err //nolint:wrapcheck // store errors say what failed
	}
	for _, e := range evs {
		if e.Kind != EventStopGaveUp || e.Subject != s.id.Agent {
			continue
		}
		var body stopBody
		if err := json.Unmarshal([]byte(e.Body), &body); err != nil {
			return "", false, fmt.Errorf("read %s event %d: %w", e.Kind, e.ID, err)
		}
		return openText(body.Messages), true, nil
	}
	return "", false, nil
}

// DescribeOpen describes open blocking messages for a person reading a
// stalled ticket.
func DescribeOpen(ms []store.Message) string {
	out := make([]openMessage, len(ms))
	for i, m := range ms {
		out[i] = openMessage{ID: m.ID, From: m.From, Body: m.Body}
	}
	return openText(out)
}

func openText(ms []openMessage) string {
	parts := make([]string, len(ms))
	for i, m := range ms {
		parts[i] = fmt.Sprintf("message %d from %s: %s", m.ID, m.From, m.Body)
	}
	return strings.Join(parts, "; ")
}

type ackArgs struct {
	Message int64  `json:"message"`
	Note    string `json:"note"`
}

type acked struct {
	Acked int64 `json:"acked"`
}

// ack is how an agent says it has handled a message. It is the only thing
// that closes a blocking message: being shown one is not acting on it.
func ack(ctx context.Context, s *Server, a ackArgs) (any, error) {
	if err := needID("message", a.Message); err != nil {
		return nil, err
	}
	all, err := s.mine(ctx, s.st.Inbox)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(all, func(m store.Message) bool { return m.ID == a.Message }) {
		return nil, fmt.Errorf("message %d is not an open message to you", a.Message)
	}
	var open []store.Pause
	if s.id.Ticket != "" {
		if open, err = s.st.OpenPauses(ctx, s.id.RunID, s.id.Ticket); err != nil {
			return nil, err //nolint:wrapcheck // dispatch adds the tool name
		}
	}
	if err := s.st.MarkRead(ctx, s.id.RunID, a.Message); err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	if err := s.pauseAcked(ctx, open, a.Message); err != nil {
		return nil, fmt.Errorf("message %d is acknowledged, but recording the lifted pause failed: %w", a.Message, err)
	}
	return acked{Acked: a.Message}, nil
}
