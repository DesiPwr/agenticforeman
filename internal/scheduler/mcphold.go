package scheduler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A pack's MCP servers are the operator's own: each person names
// their servers and their VPN differently, so the pack cannot know either,
// and only the person can turn them on. A server that cannot be reached
// holds the tickets that met it on one operator item for the run, which
// asks for the VPN and the server; answering it, or a probe of the server
// that succeeds, retries them. A server the operator has not added is put
// to them at run start.

// ServerDownQuestion begins afm's item on a server that cannot be reached;
// the server's name and a full stop follow it.
const ServerDownQuestion = "An MCP server the pack names cannot be reached: "

// MissingServerQuestion begins afm's item on a server the operator has not
// added; the server's name follows it.
const MissingServerQuestion = "The pack names an MCP server you have not added: "

// The options of the item on a server that cannot be reached, the first
// recommended.
const (
	ServerOptionRetry = "Done, retry"
	serverOptionWait  = "Leave the tickets held for now"
)

// The options of the item on a server not added, the first recommended.
const (
	missingOptionAdded = "Added it: afm gives it to agents from the run's next start"
	missingOptionGoOn  = "Go on without it"
)

// DefaultMCPProbeEvery is how often afm probes a server it holds tickets
// for: often enough to retry soon after the VPN is back, rarely enough
// that starting the server each time costs little.
const DefaultMCPProbeEvery = time.Minute

// maxProbeRetries is how many times in a run a probe that succeeded may
// retry a server's tickets. A server can start yet still not reach its
// host, so its retry is held again; past this only a person's answer
// retries them, rather than builders being spent every minute.
const maxProbeRetries = 2

// MissingServer is an MCP server a pack setting (builder_tools or
// gate_tools) names that the operator has not added.
type MissingServer struct {
	Server  string
	Setting string
}

// MCPProbe tries an operator's MCP server: nil when it answers.
type MCPProbe interface {
	ProbeMCP(ctx context.Context, server string) error
}

func serverDownQuestion(server string) string {
	return fmt.Sprintf("%s%s. Turn on your VPN and the %s MCP server, then answer %s.", ServerDownQuestion, server, server, ServerOptionRetry)
}

// downServer is the server d is afm's item on as unreachable, if it is one.
func downServer(d store.PersonDecision) (string, bool) {
	if d.Asker != decision.AskerAfm {
		return "", false
	}
	rest, ok := strings.CutPrefix(d.Question, ServerDownQuestion)
	if !ok {
		return "", false
	}
	server, _, ok := strings.Cut(rest, ". ")
	return server, ok && server != ""
}

// holdOnServer holds a stalled ticket whose builder or gate reviewer could
// not reach a pack-named MCP server, on the run's one item for that server,
// and reports whether it did. With no inbox, or an item that cannot be
// filed, the stall goes on as any other.
func (s *Scheduler) holdOnServer(ctx context.Context, st *stalled) bool {
	if len(st.servers) == 0 || s.d.Decisions == nil {
		return false
	}
	ctx = context.WithoutCancel(ctx)
	key, server := st.t.Key, st.servers[0]
	d, err := s.serverItem(ctx, server, key)
	if err != nil {
		s.log.Warn("hold the ticket on its unreachable MCP server; its stall goes on as any other", "ticket", key, "server", server, "err", err)
		return false
	}
	why := fmt.Sprintf("the MCP server %s could not be reached; decision %d asks you to turn on your VPN and that server", server, d.ID)
	b := st.body()
	b.Kind, b.Decision = HoldMCP, why
	s.stallEvent(ctx, key, EventStallHeld, b)
	s.save(ctx, store.Ticket{Key: key, State: StateHeld, Waits: decision.Waits(d), Branch: st.sb.Branch, PR: st.pr, Attempts: st.attempt})
	s.comment(ctx, key, fmt.Sprintf("afm is holding this ticket: %s. It retries it once you answer %q, "+
		"or by itself once the server answers.\n\nWork is kept: %s.", why, ServerOptionRetry, st.kept))
	s.log.Warn("held on an unreachable MCP server", "ticket", key, "server", server, "decision", d.ID)
	return true
}

// serverItem is the run's open item on server, holding key: the one open
// already, which key joins, else a new one.
func (s *Scheduler) serverItem(ctx context.Context, server, key string) (store.PersonDecision, error) {
	open, err := s.d.Decisions.RepoOpenPersonDecisions(ctx, s.cfg.RunID)
	if err != nil {
		return store.PersonDecision{}, fmt.Errorf("read the open decisions: %w", err)
	}
	for _, d := range open {
		if got, ok := downServer(d); ok && got == server && d.RunID == s.cfg.RunID {
			return s.d.Decisions.AddPersonDecisionHold(ctx, d.ID, key) //nolint:wrapcheck // store errors say what failed
		}
	}
	reason := "Each person names their MCP servers and their VPN differently, so only you can turn them on"
	if s.d.MCPProbe != nil {
		reason += "; afm also retries by itself once a probe of the server succeeds"
	}
	return decision.File(ctx, s.d.Decisions, store.PersonDecision{RunID: s.cfg.RunID, Asker: decision.AskerAfm,
		Kind: store.PersonDecisionOperator, Question: serverDownQuestion(server), Tickets: []string{key}, Hold: []string{key},
		Options: []string{ServerOptionRetry, serverOptionWait}, Recommended: 1, Reason: reason})
}

// applyServerAnswers carries out, in code, each answered item on a server:
// Done, retry resumes every ticket it holds, and waiting leaves them held
// for a person. An answered item on a server not added needs nothing
// more. An answered item on checks a review gate could not run is applied
// here too (applyGateSkip), as afm's other operator item on a held ticket.
// A resume that fails is tried again next poll.
func (s *Scheduler) applyServerAnswers(ctx context.Context, l *loop) {
	if s.d.Decisions == nil {
		return
	}
	ds, err := s.unappliedDecisions(ctx)
	if err != nil {
		s.log.Warn("list answered decisions on MCP servers", "err", err)
		return
	}
	for _, d := range ds {
		if server, ok := downServer(d); ok {
			s.applyServerDown(ctx, l, d, server)
			continue
		}
		if gateSkipDecision(d) {
			s.applyGateSkip(ctx, d)
			continue
		}
		if d.Asker == decision.AskerAfm && strings.HasPrefix(d.Question, MissingServerQuestion) {
			s.markApplied(ctx, d)
		}
	}
}

// applyServerDown resumes, or keeps held, each ticket d holds.
func (s *Scheduler) applyServerDown(ctx context.Context, l *loop, d store.PersonDecision, server string) {
	a := &applying{d: d, tell: map[string][]string{}, changed: map[string][]string{}}
	retry := d.Options[d.Answer-1] == ServerOptionRetry
	if retry && d.AnsweredBy == decision.AskerAfm {
		l.probeRetries[server]++
	}
	for _, key := range d.Hold {
		if !retry {
			detail := fmt.Sprintf("It stays held until a person resumes it, the MCP server %s being off.", server)
			s.applyStep(ctx, a, key, StepKept, detail)
			a.changed[key] = append(a.changed[key], detail)
			continue
		}
		note := fmt.Sprintf("The MCP server %s, which could not be reached, is back: %s. Carry on with the ticket, "+
			"using it where you needed it.", server, chosen(d))
		err := s.resumeByDecision(ctx, key, store.Resume{TicketKey: key, By: d.AnsweredBy, Note: note,
			Reason: fmt.Sprintf(reasonHeldForDecision+"%d: %s", d.ID, d.Question), Session: s.builderSession(ctx, key, d.RunID)})
		if err != nil {
			s.log.Warn("resume a ticket held on an MCP server; the next poll tries again", "ticket", key, "decision", d.ID, "err", err)
			return
		}
		delete(l.probedAt, server)
		s.applyStep(ctx, a, key, StepResumed, "Retries now the MCP server "+server+" is back.")
		a.changed[key] = append(a.changed[key], "It was held until the MCP server "+server+" was back, and is retried.")
	}
	for _, key := range d.Hold {
		s.appliedComment(ctx, a, key)
	}
	s.markApplied(ctx, d)
}

func (s *Scheduler) markApplied(ctx context.Context, d store.PersonDecision) {
	if err := s.d.Decisions.MarkPersonDecisionApplied(ctx, d.ID); err != nil {
		s.log.Warn("mark the decision applied", "decision", d.ID, "err", err)
	}
}

// probeServers probes, at most every MCPProbeEvery, each server an open
// item of the run holds tickets for. A probe that succeeds answers the item
// Done, retry as afm, which the next pass applies. Probes run apart from
// the loop: starting a server can take seconds.
func (s *Scheduler) probeServers(ctx context.Context, l *loop) {
	if s.d.MCPProbe == nil || s.d.Decisions == nil {
		return
	}
	open, err := s.d.Decisions.RepoOpenPersonDecisions(ctx, s.cfg.RunID)
	if err != nil {
		s.log.Warn("read the open decisions to probe MCP servers", "err", err)
		return
	}
	every := s.cfg.MCPProbeEvery
	if every <= 0 {
		every = DefaultMCPProbeEvery
	}
	now := s.cfg.Clock()
	for _, d := range open {
		server, ok := downServer(d)
		if !ok || d.RunID != s.cfg.RunID || now.Sub(l.probedAt[server]) < every || l.probeRetries[server] >= maxProbeRetries {
			continue
		}
		l.probedAt[server] = now
		go s.probe(context.WithoutCancel(ctx), d.ID, server)
	}
}

// probe tries server and, when it answers, answers decision id to retry.
func (s *Scheduler) probe(ctx context.Context, id int64, server string) {
	if err := s.d.MCPProbe.ProbeMCP(ctx, server); err != nil {
		s.log.Info("the MCP server still cannot be reached", "server", server, "err", err)
		return
	}
	note := fmt.Sprintf("afm's probe of the MCP server %s succeeded", server)
	// Option 1 is Done, retry.
	_, err := decision.Answer(ctx, s.d.Decisions, id, "1", note, decision.AskerAfm, decision.ViaAfm)
	if err != nil && !errors.Is(err, store.ErrClosed) {
		s.log.Warn("answer the item on an MCP server that is back", "server", server, "decision", id, "err", err)
		return
	}
	s.log.Info("the MCP server answers again; its held tickets retry", "server", server, "decision", id)
}

// askMissingServers puts each MCP server the pack names that the operator
// has not added to them, once per run: an item already open for it in the
// run is not asked again. It names the run's planned tickets, which may
// need it, and holds none of them.
func (s *Scheduler) askMissingServers(ctx context.Context) {
	if len(s.cfg.MissingServers) == 0 || s.d.Decisions == nil {
		return
	}
	p := s.planNow()
	if p == nil || len(p.Keys()) == 0 {
		s.log.Warn("the pack names MCP servers the operator has not added, and the run has no tickets to ask about them with",
			"servers", s.cfg.MissingServers)
		return
	}
	open, err := s.d.Decisions.RepoOpenPersonDecisions(ctx, s.cfg.RunID)
	if err != nil {
		s.log.Warn("read the open decisions to ask about missing MCP servers", "err", err)
		return
	}
	for _, m := range s.cfg.MissingServers {
		q := fmt.Sprintf("%s%s, which its %s name. Add it under that name with claude mcp add, "+
			"turning on your VPN first if it needs one.", MissingServerQuestion, m.Server, m.Setting)
		if askedIn(open, s.cfg.RunID, q) {
			continue
		}
		_, err := decision.File(ctx, s.d.Decisions, store.PersonDecision{RunID: s.cfg.RunID, Asker: decision.AskerAfm,
			Kind: store.PersonDecisionOperator, Question: q, Tickets: p.Keys(), Options: []string{missingOptionAdded, missingOptionGoOn},
			Recommended: 1, Reason: "Each person names their MCP servers differently, so the pack cannot add it for you; " +
				"until it is added, the tools of it the pack names fail"})
		if err != nil {
			s.log.Warn("ask about an MCP server the operator has not added", "server", m.Server, "err", err)
		}
	}
}

// askedIn reports whether open holds the run's item asking q.
func askedIn(open []store.PersonDecision, runID int64, q string) bool {
	for _, d := range open {
		if d.RunID == runID && d.Asker == decision.AskerAfm && d.Question == q {
			return true
		}
	}
	return false
}
