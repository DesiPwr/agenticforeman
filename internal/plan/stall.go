package plan

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// What the architect may decide for a stalled ticket.
const (
	StallRetry = "retry" // a new builder session from the recovery ref
	StallSplit = "split" // the parts are filed through ticket_request; the original is held
	StallHold  = "hold"  // held for a person
	// StallElsewhere: the ticket belongs in another repo than the run's;
	// the run takes it out and afm plans it on that repo.
	StallElsewhere = "elsewhere"
)

// Stall is a ticket whose builder stalled: why, the recovery ref its work is
// kept in, and what that work changed against the base. Blockers says how
// GitHub has the pull requests of its blockers built in other repos, empty
// when it has none.
type Stall struct {
	Ticket   Ticket
	Reason   string
	Ref      string
	Changed  string
	Blockers string
}

const undecidedStall = "the architect did not decide in two turns, so the ticket is held for a person"

// DecideStall has the architect retry, split or hold a stalled ticket, in
// fresh turns. A split counts only once the turn has filed at least one part
// through the hub's ticket_request tool; two turns that decide nothing hold
// the ticket.
func (a *Architect) DecideStall(ctx context.Context, st Stall) (Ruling, error) {
	question := fmt.Sprintf("%s stalled. Retry it with a new builder, split it, or hold it for a person?", st.Ticket.Key)
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\nTicket %s: %s\n%s\n", question, st.Ticket.Key, st.Ticket.Title, st.Ticket.Description)
	fmt.Fprintf(&b, "\nWhy it stalled:\n%s\n", st.Reason)
	fmt.Fprintf(&b, "\nIts work is kept in the recovery ref %s. What it changed against the base:\n%s\n",
		cmp.Or(st.Ref, "(no recovery ref was made)"), cmp.Or(strings.TrimRight(st.Changed, "\n"), "(nothing)"))
	if st.Blockers != "" {
		fmt.Fprintf(&b, "\n%s\n", strings.TrimSpace(st.Blockers))
	}
	reply := `Choose one:
- retry: a new builder session starts from the recovery ref, told why this one stalled. Choose it when a fresh attempt can fix the cause. A ticket is retried once.
- split: the ticket is too big or mixes separate pieces of work. File each part first with the hub's ticket_request tool (summary, description, and the tickets it blocks); the original is then held.
- elsewhere: the ticket's work belongs in another repo than this run's, such as a front-end ticket in an API run. Name that repo as owner/name in "repo"; afm takes the ticket out of this run and plans it on that repo, asking no person.
- hold: only a person can unblock it, such as unclear or contradictory criteria. Say what they must decide.
Then end your reply with exactly one JSON object:
{"decision": "retry", "reason": "<one or two sentences>"}
or, for elsewhere, {"decision": "elsewhere", "repo": "<owner/name>", "reason": "<one or two sentences>"}
The decision must be one of retry, split, elsewhere or hold.`
	before, err := a.partsFiled(ctx)
	if err != nil {
		return Ruling{}, err
	}
	return a.broker(ctx, ask{kind: store.DecisionStall, question: question, body: b.String(), reply: reply, tickets: []string{st.Ticket.Key}}, "",
		func(ctx context.Context, text string) (Ruling, bool, error) { return a.stallRuling(ctx, text, before) },
		func(context.Context) (Ruling, error) {
			return Ruling{Decision: StallHold, Reason: undecidedStall, ByConductor: true}, nil
		})
}

type stallReply struct {
	Decision string `json:"decision"`
	Repo     string `json:"repo,omitempty"`
	Reason   string `json:"reason"`
}

// stallRuling reads the decision from the reply. A split with no part filed
// since before is not acted on: holding the original would leave its work
// in no ticket.
func (a *Architect) stallRuling(ctx context.Context, text string, before int) (Ruling, bool, error) {
	var r stallReply
	if err := decodeStrict(text, &r); err != nil {
		return Ruling{}, false, fmt.Errorf("%w: %w", errUnusable, err)
	}
	switch {
	case !slices.Contains([]string{StallRetry, StallSplit, StallElsewhere, StallHold}, r.Decision):
		return Ruling{}, false, fmt.Errorf("%w: decision %q is not retry, split, elsewhere or hold", errUnusable, r.Decision)
	case strings.TrimSpace(r.Reason) == "":
		return Ruling{}, false, fmt.Errorf("%w: the reply gives no reason", errUnusable)
	case r.Decision == StallElsewhere && !strings.Contains(strings.TrimSpace(r.Repo), "/"):
		return Ruling{}, false, fmt.Errorf("%w: elsewhere must name the repo as owner/name", errUnusable)
	}
	if r.Decision == StallElsewhere {
		return Ruling{Decision: r.Decision, Reason: r.Reason, Repo: strings.TrimSpace(r.Repo)}, true, nil
	}
	if r.Decision == StallSplit {
		after, err := a.partsFiled(ctx)
		if err != nil {
			return Ruling{}, false, err
		}
		if after <= before {
			return Ruling{}, false, fmt.Errorf("%w: a split must file its parts with ticket_request first", errUnusable)
		}
	}
	return Ruling{Decision: r.Decision, Reason: r.Reason}, true, nil
}

// partsFiled counts the tickets the architect has asked for in this run. Its
// turns run one at a time, so the count's growth is the current turn's.
func (a *Architect) partsFiled(ctx context.Context) (int, error) {
	evs, err := a.rec.ListSubjectEvents(ctx, a.cfg.RunID, hub.RoleArchitect, hub.EventTicketRequest)
	if err != nil {
		return 0, fmt.Errorf("read the architect's ticket requests: %w", err)
	}
	return len(evs), nil
}
