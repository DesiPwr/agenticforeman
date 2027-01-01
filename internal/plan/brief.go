package plan

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// architectBrief is the architect's role. It carries the rules it judges by;
// the rules that must hold are enforced by the conductor, not by this text.
const architectBrief = `You are the architect for this repo's afm run. afm builds tickets in parallel with builder agents.
You decide; the conductor (code) enforces. You do not edit files. Answer each question with one decision.

Rules (docs/design.md, Planning and Brokering):
- A surface is code or schema more than one ticket may touch. A ticket produces a surface it changes and consumes one it only uses.
- Producers are foundation tickets: they run first, and their first deliverable is the surface's contract.
- A consumer waits until every surface it consumes that another ticket in the run produces has a frozen contract. It builds against a surface no ticket in the run produces as it is on the base branch.
- Two tickets on one surface overlap in one of two ways. Defining: one defines the contract the other uses, so the definer goes first and its contract is frozen. Additive: the surface is additive and both only add to it, so neither waits; both build from the base at once and the one that merges second is brought up to date and its conflicts resolved before it merges.
- Two producers of a non-additive surface never build at the same time, and it has one lease holder at a time.
- Producers of an additive surface may build at the same time; a clash in a file two of them edit is caught when the first merges and the base is merged into the other. A surface stays additive only while each producer adds new files or entries; a ticket that edits what another adds makes it non-additive.
- Do not make a shared test or docs folder a surface when each ticket only adds its own files there: such files are not shared.
- A frozen contract changes only by a new version, which pauses its consumers. Refuse a change when an alternative avoids breaking them.
- Build order: foundation tickets first, then tickets that unblock the most others, then smaller tickets.
- When the requirements do not settle a question, say so in your reason rather than guess.
- When only a person can decide, such as two tickets' criteria that conflict, put it to them with the hub's ask_person tool: the question, the tickets it affects, 2 to 4 options, the one you recommend and why, and in hold the tickets that must wait for the answer, and its kind: product for requirements, scope or behaviour (and whenever you are unsure), ticket-request for filing, moving or splitting tickets, operator for the build host, tooling or afm itself. Then decide the request in front of you as the rules say; you get a message with the person's answer.
- Be consistent with your past decisions unless a new fact changes them, and say when it does.`

// ErrPromptTooLarge means a turn's prompt was over maxPromptChars, so it was
// not sent. The error says what made it large.
var ErrPromptTooLarge = errors.New("the architect's prompt is too large to send")

// maxPromptChars is the largest prompt sent to the architect, in characters:
// about 125,000 tokens, well inside the model's context with room for the
// brief, the repo it reads and its reply. Over it, the agent would only fail
// with "Prompt is too long", which names nothing to fix.
const maxPromptChars = 500_000

// maxRecordsChars is the most of a prompt the run's decision records may
// take. A long run's records grow without end, and unbounded they push every
// later turn over maxPromptChars, so no question is decided at all.
const maxRecordsChars = 250_000

// prompt is one turn's prompt, checked against maxPromptChars before it is
// sent.
func (a *Architect) prompt(ctx context.Context, q ask, problem error) (string, error) {
	p, err := a.buildPrompt(ctx, q, problem)
	if err != nil {
		return "", err
	}
	if len(p) <= maxPromptChars {
		return p, nil
	}
	cause := fmt.Sprintf("the question's text is %d characters", len(q.body))
	if q.large != nil {
		cause = q.large()
	}
	return "", fmt.Errorf("%w: %q is %d characters, over the limit of %d: %s",
		ErrPromptTooLarge, q.question, len(p), maxPromptChars, cause)
}

// buildPrompt is one turn's prompt: the run's decision records, the hub's
// state now, the question, and the reply format. problem, when set, is why
// the last reply could not be used.
func (a *Architect) buildPrompt(ctx context.Context, q ask, problem error) (string, error) {
	records, err := a.records(ctx)
	if err != nil {
		return "", err
	}
	state, err := a.hubState(ctx)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("# Your decision records so far, oldest first\n" + records)
	b.WriteString("\n# The hub's state now\n" + state)
	b.WriteString("\n# Question\n" + q.body + "\n")
	if q.reply != "" {
		b.WriteString("\n# Decide\n" + q.reply + "\n")
		if problem != nil {
			fmt.Fprintf(&b, "\nYour last turn did not decide: %v. Decide now with the hub's tools.\n", problem)
		}
		return b.String(), nil
	}
	b.WriteString("\n# Reply\nReply with exactly one JSON object and nothing else:\n" + q.format + "\n")
	if problem != nil {
		fmt.Fprintf(&b, "\nYour previous reply could not be used: %v. Reply with only the JSON object.\n", problem)
	}
	return b.String(), nil
}

func (a *Architect) records(ctx context.Context) (string, error) {
	ds, err := a.rec.ListDecisions(ctx, a.cfg.RunID)
	if err != nil {
		return "", fmt.Errorf("read decision records: %w", err)
	}
	if len(ds) == 0 {
		return "(none yet)\n", nil
	}
	lines := make([]string, len(ds))
	for i, d := range ds {
		lines[i] = fmt.Sprintf("%d. %s\n", i+1, compactJSON(map[string]any{
			"question": d.Question, "decision": d.Answer, "reason": d.Reason, "tickets": d.Tickets,
		}))
	}
	return newestRecords(lines), nil
}

// newestRecords joins the newest lines that fit in maxRecordsChars, oldest
// first, and says how many older ones it left out.
func newestRecords(lines []string) string {
	from, size := len(lines), 0
	for from > 0 && size+len(lines[from-1]) <= maxRecordsChars {
		from--
		size += len(lines[from])
	}
	kept := strings.Join(lines[from:], "")
	if from == 0 {
		return kept
	}
	return fmt.Sprintf("(%d older records are left out to keep this short)\n", from) + kept
}

// hubState is what the records alone do not say: leases held, tickets by
// state, and frozen contract versions. A fresh turn that does not know who
// holds a lease can split a ticket wrongly.
func (a *Architect) hubState(ctx context.Context) (string, error) {
	var b strings.Builder
	leases, err := a.rec.ListLeases(ctx, a.cfg.RunID)
	if err != nil {
		return "", fmt.Errorf("read leases: %w", err)
	}
	// Each lease shows the request it is open under in this run, the only
	// one a ruling may name (the hub refuses others).
	b.WriteString("Leases held:\n")
	held := 0
	for _, l := range leases {
		if l.State != store.LeaseGranted {
			continue
		}
		fmt.Fprintf(&b, "- %s held by %s under request %d", l.Surface, l.TicketKey, l.ID)
		if l.CarriedFrom != 0 {
			fmt.Fprintf(&b, ", carried from run %d's request %d", l.CarriedRun, l.CarriedFrom)
		}
		b.WriteString("\n")
		held++
	}
	none(&b, held)

	tickets, err := a.rec.ListTickets(ctx, a.cfg.RunID)
	if err != nil {
		return "", fmt.Errorf("read tickets: %w", err)
	}
	byState := map[string][]string{}
	for _, t := range tickets {
		byState[t.State] = append(byState[t.State], t.Key)
	}
	states := make([]string, 0, len(byState))
	for s := range byState {
		states = append(states, s)
	}
	slices.Sort(states)
	b.WriteString("Tickets by state:\n")
	for _, s := range states {
		fmt.Fprintf(&b, "- %s: %s\n", s, strings.Join(byState[s], ", "))
	}
	none(&b, len(states))

	frozen, err := a.frozen(ctx)
	if err != nil {
		return "", err
	}
	b.WriteString("Frozen contracts:\n")
	for _, f := range frozen {
		fmt.Fprintf(&b, "- %s v%d\n", f.Surface, f.Version)
	}
	none(&b, len(frozen))
	return b.String(), nil
}

func none(b *strings.Builder, n int) {
	if n == 0 {
		b.WriteString("- none\n")
	}
}

func (a *Architect) frozen(ctx context.Context) ([]store.ContractVersion, error) {
	surfaces, err := a.rec.ListSurfaces(ctx, a.cfg.RunID)
	if err != nil {
		return nil, fmt.Errorf("read surfaces: %w", err)
	}
	var out []store.ContractVersion
	for _, s := range surfaces {
		cv, err := a.rec.FrozenContract(ctx, a.cfg.RunID, store.SurfaceRef(s.Repo, s.Name))
		switch {
		case errors.Is(err, store.ErrNotFound):
			continue
		case err != nil:
			return nil, fmt.Errorf("read frozen contracts: %w", err)
		}
		out = append(out, cv)
	}
	return out, nil
}
