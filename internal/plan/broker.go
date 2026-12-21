package plan

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/claudecli"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Rulings on a request made during a run.
const (
	RulingFrozen  = "frozen"
	RulingRefused = "refused"
	RulingGranted = "granted"
	// RulingWaiting is a claim the architect granted on a surface another
	// ticket holds alone: it waits for that ticket to let go.
	RulingWaiting = hub.LeaseWaiting
)

// Ruling is the decision on one request made during a run. ByConductor is
// set when the architect did not decide, so the conductor refused it: a
// request is never left undecided. Version is the contract version an
// accepted change request published. Migration is the migration id the DB
// agent gave with a granted claim. Holder is the ticket a waiting claim
// waits for. PersonDecision is the decision a builder's question was passed
// to a person as.
type Ruling struct {
	Decision       string
	Reason         string
	ByConductor    bool
	Version        int
	Migration      string
	Holder         string
	PersonDecision int64
	// Repo is the repo, owner/name, a stall decided elsewhere belongs in.
	Repo string
}

// Proposal is a contract version a producer's builder proposed, with the
// tickets that build against the surface, so the architect can check it
// against their needs.
type Proposal struct {
	Contract  store.ContractVersion
	Consumers []Ticket
}

// Claim is a lease a builder asked for during a run, and its ticket.
type Claim struct {
	Lease  store.Lease
	Ticket Ticket
}

// brokerBrief is added to the architect's role for decisions taken during a
// run, which it makes through the hub's tools rather than a JSON reply.
const brokerBrief = `

During a run you decide builders' requests with the hub's tools:
- A proposed contract: freeze it with contract_freeze, or refuse it with contract_refuse and a reason its author can act on.
- A lease claim: grant it or refuse it with grant, with a reason. A claim you would grant but for another ticket holding the surface alone, grant: afm keeps it waiting and grants it when the holder lets go. Refuse only for another reason, saying whether to split the work. A ticket in the plan that needs a surface the plan did not give it is a gap in the plan: say so in your reason, naming the tickets that should share a conflict set next time.
- A request to change a frozen contract: decide it with contract_change_decide. Refuse it with the alternative the asker should take, or accept it with the whole new version, which pauses every consumer.
- A builder's question or blocking message: answer it with send, or, when only a person can settle it, pass it to them with ask_person naming its ticket.
- A stalled ticket: retry it, split it (filing each part with ticket_request first), or hold it for a person.
- A person's answer to a decision you put to them: say how it changes the affected tickets' criteria and the frozen contracts they share; afm rewrites the criteria, gives each contract its next version and resumes the held tickets.
A turn that decides nothing is retried once; then the conductor refuses the request.`

// architectAgent is the architect as the hub knows it: not on one ticket.
var architectAgent = runtime.Agent{Role: hub.RoleArchitect, Name: hub.RoleArchitect}

const undecidedReason = "the architect did not decide in two turns; ask a person, or try again later"

// DecideContract has the architect freeze or refuse a proposed contract
// version, in fresh turns through the hub's tools, and tells the producer.
func (a *Architect) DecideContract(ctx context.Context, p Proposal) (Ruling, error) {
	cv := p.Contract
	question := fmt.Sprintf("Freeze or refuse the %s contract v%d proposed by %s?", cv.Surface, cv.Version, cv.Author)
	body, err := a.proposalBody(ctx, question, p)
	if err != nil {
		return Ruling{}, err
	}
	reply := fmt.Sprintf("Call contract_freeze(surface %q, version %d) or contract_refuse(surface %q, version %d, reason). "+
		"Then end your reply with one line: Reason: <one or two sentences>.", cv.Surface, cv.Version, cv.Surface, cv.Version)
	tickets := []string{}
	if t := strings.TrimPrefix(cv.Author, hub.RoleBuilder+"-"); t != cv.Author {
		tickets = append(tickets, t)
	}
	for _, c := range p.Consumers {
		tickets = append(tickets, c.Key)
	}
	ru, err := a.broker(ctx, ask{kind: store.DecisionContract, question: question, body: body, reply: reply, tickets: tickets}, fmt.Sprintf("v%d", cv.Version),
		func(ctx context.Context, text string) (Ruling, bool, error) { return a.contractRuling(ctx, cv, text) },
		refused(func(ctx context.Context) error {
			return a.rec.RefuseContract(ctx, a.cfg.RunID, store.SurfaceRef(cv.Repo, cv.Surface), cv.Version, undecidedReason) //nolint:wrapcheck // store errors say what failed
		}))
	if err != nil {
		return Ruling{}, err
	}
	msg := fmt.Sprintf("Your contract for %s v%d is frozen: %s Consumers now build against it.", cv.Surface, cv.Version, ru.Reason)
	if ru.Decision == RulingRefused {
		msg = fmt.Sprintf("Your contract for %s v%d was refused: %s Change it and propose it again with contract_propose.", cv.Surface, cv.Version, ru.Reason)
	}
	return ru, a.tell(ctx, cv.Author, msg)
}

func (a *Architect) proposalBody(ctx context.Context, question string, p Proposal) (string, error) {
	cv := p.Contract
	surfaces, err := a.rec.ListSurfaces(ctx, a.cfg.RunID)
	if err != nil {
		return "", fmt.Errorf("read surfaces: %w", err)
	}
	var b strings.Builder
	b.WriteString(question + "\nCheck it against the requirements and every consumer's needs.\n")
	if i := slices.IndexFunc(surfaces, func(s store.Surface) bool { return s.Repo == cv.Repo && s.Name == cv.Surface }); i >= 0 {
		fmt.Fprintf(&b, "\nSurface %s: paths %s, contract file %s\n", cv.Surface, strings.Join(surfaces[i].Paths, ", "),
			cmp.Or(surfaces[i].Contract, "none (afm keeps the contract)"))
	}
	b.WriteString("\nConsumers:\n")
	for _, c := range p.Consumers {
		fmt.Fprintf(&b, "- %s: %s\n%s\n", c.Key, c.Title, c.Description)
	}
	none(&b, len(p.Consumers))
	fmt.Fprintf(&b, "\nThe proposed contract, v%d:\n%s\n", cv.Version, cv.Body)
	return b.String(), nil
}

// contractRuling reads what the architect's turn did to the version.
func (a *Architect) contractRuling(ctx context.Context, cv store.ContractVersion, text string) (Ruling, bool, error) {
	vs, err := a.rec.ListContractVersions(ctx, a.cfg.RunID, store.SurfaceRef(cv.Repo, cv.Surface))
	if err != nil {
		return Ruling{}, false, fmt.Errorf("read the contract: %w", err)
	}
	i := slices.IndexFunc(vs, func(v store.ContractVersion) bool { return v.Version == cv.Version })
	switch {
	case i < 0:
		return Ruling{}, false, fmt.Errorf("contract %s v%d: %w", cv.Surface, cv.Version, store.ErrNotFound)
	case !vs[i].FrozenAt.IsZero():
		return Ruling{Decision: RulingFrozen, Reason: replyReason(text)}, true, nil
	case !vs[i].RefusedAt.IsZero():
		return Ruling{Decision: RulingRefused, Reason: vs[i].RefusedReason}, true, nil
	}
	return Ruling{}, false, nil
}

// DecideClaim has the architect grant or refuse a lease request, in fresh
// turns through the hub's tools, and tells the builder. A claim on a surface
// another role owns is refused at once: that role grants it, and only the
// architect runs during a build. A claim the architect grants on a surface
// another ticket holds alone waits for that ticket to let go.
func (a *Architect) DecideClaim(ctx context.Context, c Claim) (Ruling, error) {
	l := c.Lease
	surfaces, err := a.rec.ListSurfaces(ctx, a.cfg.RunID)
	if err != nil {
		return Ruling{}, fmt.Errorf("read surfaces: %w", err)
	}
	i := slices.IndexFunc(surfaces, func(s store.Surface) bool { return s.Repo == l.Repo && s.Name == l.Surface })
	if i >= 0 && surfaces[i].Owner != "" {
		why := fmt.Sprintf("leases on %s are granted by the %s role, and no %s agent runs in this run; ask a person", l.Surface, surfaces[i].Owner, surfaces[i].Owner)
		if err := a.rec.SetLeaseState(ctx, a.cfg.RunID, l.ID, store.LeaseRefused, why); err != nil {
			return Ruling{}, fmt.Errorf("refuse lease request %d: %w", l.ID, err)
		}
		ru := Ruling{Decision: RulingRefused, Reason: why, ByConductor: true}
		return ru, a.tellClaim(ctx, l, ru)
	}
	holder, err := a.holderOf(ctx, l, i >= 0 && surfaces[i].Additive)
	if err != nil {
		return Ruling{}, err
	}
	question := fmt.Sprintf("Grant or refuse %s's claim on %s (request %d)?", l.TicketKey, l.Surface, l.ID)
	body := fmt.Sprintf("%s\nTicket %s: %s\nWhy it asks: %s\n", question, c.Ticket.Key, c.Ticket.Title, cmp.Or(l.Reason, "(no reason given)"))
	tickets := []string{l.TicketKey}
	if holder != "" {
		body += fmt.Sprintf("\n%s holds %s now, and it allows one holder at a time. If you would grant this claim once %s is done, grant it: "+
			"afm keeps it waiting, grants it when %s lets go, and resumes the builder. Refuse it only for another reason.\n", holder, l.Surface, holder, holder)
		tickets = append(tickets, holder)
	}
	reply := fmt.Sprintf("Call grant(request %d, yes true or false, reason). Then end your reply with one line: Reason: <one or two sentences>.", l.ID)
	ru, err := a.broker(ctx, ask{kind: store.DecisionLease, question: question, body: body, reply: reply, tickets: tickets}, "",
		func(ctx context.Context, _ string) (Ruling, bool, error) { return a.claimRuling(ctx, l) },
		refused(func(ctx context.Context) error {
			return a.rec.SetLeaseState(ctx, a.cfg.RunID, l.ID, store.LeaseRefused, undecidedReason) //nolint:wrapcheck // store errors say what failed
		}))
	if err != nil {
		return Ruling{}, err
	}
	return ru, a.tellClaim(ctx, l, ru)
}

// holderOf is the ticket other than the claimant holding the claimed
// surface, when it allows one holder at a time; "" when none does.
func (a *Architect) holderOf(ctx context.Context, l store.Lease, additive bool) (string, error) {
	if additive {
		return "", nil
	}
	leases, err := a.rec.ListLeases(ctx, a.cfg.RunID)
	if err != nil {
		return "", fmt.Errorf("read leases: %w", err)
	}
	i := slices.IndexFunc(leases, func(x store.Lease) bool {
		return x.Repo == l.Repo && x.Surface == l.Surface && x.State == store.LeaseGranted && x.TicketKey != l.TicketKey
	})
	if i < 0 {
		return "", nil
	}
	return leases[i].TicketKey, nil
}

func (a *Architect) claimRuling(ctx context.Context, l store.Lease) (Ruling, bool, error) {
	leases, err := a.rec.ListLeases(ctx, a.cfg.RunID)
	if err != nil {
		return Ruling{}, false, fmt.Errorf("read leases: %w", err)
	}
	i := slices.IndexFunc(leases, func(x store.Lease) bool { return x.ID == l.ID })
	if i < 0 {
		return Ruling{}, false, fmt.Errorf("lease request %d: %w", l.ID, store.ErrNotFound)
	}
	switch leases[i].State {
	case store.LeaseGranted, store.LeaseReleased:
		return Ruling{Decision: RulingGranted, Reason: leases[i].Reason}, true, nil
	case store.LeaseRefused:
		return Ruling{Decision: RulingRefused, Reason: leases[i].Reason}, true, nil
	}
	return a.waitRuling(ctx, l)
}

// waitRuling is the ruling on a claim the architect's grant kept waiting.
// Its reason says the plan missed the surface, so the next plan can put
// both tickets in one conflict set. The conductor adds that, so it is in
// the decision whatever the architect wrote.
func (a *Architect) waitRuling(ctx context.Context, l store.Lease) (Ruling, bool, error) {
	waits, err := a.rec.WaitingLeases(ctx, a.cfg.RunID)
	if err != nil {
		return Ruling{}, false, fmt.Errorf("read waiting leases: %w", err)
	}
	i := slices.IndexFunc(waits, func(w store.LeaseWait) bool { return w.Request == l.ID })
	if i < 0 {
		return Ruling{}, false, nil
	}
	w := waits[i]
	missed := fmt.Sprintf("The plan did not give %s %s, which %s holds; the next plan should put %s and %s in one conflict set.",
		w.Ticket, w.Surface, w.Holder, w.Ticket, w.Holder)
	if why := strings.TrimRight(strings.TrimSpace(w.Reason), "."); why != "" {
		missed = why + ". " + missed
	}
	return Ruling{Decision: RulingWaiting, Reason: missed, Holder: w.Holder}, true, nil
}

func (a *Architect) tellClaim(ctx context.Context, l store.Lease, ru Ruling) error {
	msg := fmt.Sprintf("Your claim on %s (request %d) was %s: %s", l.Surface, l.ID, ru.Decision, ru.Reason)
	switch ru.Decision {
	case RulingGranted:
		msg += " You may now edit inside it."
	case RulingWaiting:
		msg = fmt.Sprintf("Your claim on %s (request %d) waits for %s, which holds it; it allows one holder at a time. "+
			"Do not report blocked: commit what you have now and end your turn with your afm-report block. "+
			"afm resumes this session with the lease granted once %s releases it or leaves building.", l.Surface, l.ID, ru.Holder, ru.Holder)
	}
	return a.tell(ctx, hub.BuilderName(l.TicketKey), msg)
}

// errUnusable marks a reply ruled cannot act on: the turn counts as one
// that decided nothing, and the next is told why.
var errUnusable = errors.New("the reply cannot be used")

// broker runs fresh architect turns until one decides the request, at most
// two, then has the conductor decide it with undecided. Each ruling is
// recorded as a decision. A turn that fails is counted as one that decided
// nothing, except an auth failure, the usage cap or a cancel, which end the
// run's turns and are returned as they are.
func (a *Architect) broker(ctx context.Context, q ask, label string,
	ruled func(ctx context.Context, text string) (Ruling, bool, error),
	undecided func(ctx context.Context) (Ruling, error),
) (Ruling, error) {
	var problem error
	for range 2 {
		prompt, err := a.prompt(ctx, q, problem)
		if err != nil {
			return Ruling{}, err
		}
		brief := architectBrief + brokerBrief
		res, err := a.rt.Start(ctx, runtime.Request{Dir: a.cfg.Dir, Brief: brief, Prompt: prompt, Args: a.args(a.cfg.Dir), Agent: architectAgent})
		if stops(ctx, err) {
			return Ruling{}, fmt.Errorf("architect turn: %w", err)
		}
		if err != nil {
			problem = fmt.Errorf("the turn failed: %w", err)
			continue
		}
		ru, ok, err := ruled(ctx, res.Text)
		if errors.Is(err, errUnusable) {
			problem = err
			continue
		}
		if err != nil {
			return Ruling{}, err
		}
		if ok {
			return ru, a.recordRuling(ctx, q, label, ru)
		}
		problem = errors.New("no hub tool call decided the request")
	}
	ru, err := undecided(ctx)
	if err != nil {
		return Ruling{}, err
	}
	return ru, a.recordRuling(ctx, q, label, ru)
}

// refused is the conductor's ruling on a request the architect left
// undecided: refuse undoes what was asked, and the request is refused.
func refused(refuse func(ctx context.Context) error) func(ctx context.Context) (Ruling, error) {
	return func(ctx context.Context) (Ruling, error) {
		if err := refuse(ctx); err != nil {
			return Ruling{}, fmt.Errorf("refuse an undecided request: %w", err)
		}
		return Ruling{Decision: RulingRefused, Reason: undecidedReason, ByConductor: true}, nil
	}
}

func stops(ctx context.Context, err error) bool {
	return err != nil && (ctx.Err() != nil || errors.Is(err, claudecli.ErrAuth) || errors.Is(err, claudecli.ErrUsageCap))
}

// recordRuling records the ruling as a decision; label, such as "v1", names
// what was ruled on; with none, a ruling that published a version names it.
func (a *Architect) recordRuling(ctx context.Context, q ask, label string, ru Ruling) error {
	if label == "" && ru.Version > 0 {
		label = fmt.Sprintf("v%d", ru.Version)
	}
	answer := strings.TrimSpace(ru.Decision + " " + label)
	if ru.ByConductor {
		answer += " (by the conductor)"
	}
	_, err := a.rec.RecordDecision(ctx, store.Decision{RunID: a.cfg.RunID, Kind: q.kind, Question: q.question, Answer: answer, Reason: ru.Reason, Tickets: q.tickets})
	if err != nil {
		return fmt.Errorf("record the architect's decision: %w", err)
	}
	return nil
}

func (a *Architect) tell(ctx context.Context, to, body string) error {
	_, err := a.rec.SendMessage(ctx, store.Message{RunID: a.cfg.RunID, From: hub.RoleArchitect, To: to, Kind: store.KindInfo, Body: body})
	if err != nil {
		return fmt.Errorf("tell %s the ruling: %w", to, err)
	}
	return nil
}

// replyReason is the reason line ending the architect's reply, or its last
// line when it gave none.
func replyReason(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if r, ok := strings.CutPrefix(strings.TrimSpace(lines[i]), "Reason:"); ok {
			return strings.TrimSpace(r)
		}
	}
	return strings.TrimSpace(lines[len(lines)-1])
}
