package plan

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// placeSplit is the placing answer for a ticket that needs changes in more
// than one repo.
const placeSplit = "split"

const splitQuestionText = "be split into one ticket per repo"

// EventTicketSplit is recorded on a ticket the architect split at planning;
// its body is the Split.
const EventTicketSplit = "ticket_split"

// TicketFiler files the tickets a split makes. tracker.Tracker is one.
type TicketFiler interface {
	Create(ctx context.Context, nt tracker.NewTicket) (tracker.Ticket, error)
	Link(ctx context.Context, from, to string, kind tracker.LinkKind) error
	Comment(ctx context.Context, key, body string) error
}

// Split is a ticket split into one ticket per repo, and the contract
// between the parts. Parts are in the order filed, the producer first.
type Split struct {
	Key      string        `json:"key"`
	Title    string        `json:"title"`
	Reason   string        `json:"reason"`
	Parts    []SplitPart   `json:"parts"`
	Contract SplitContract `json:"contract"`
}

// SplitPart is one filed part of a split: its ticket and repo.
type SplitPart struct {
	Key      string   `json:"key"`
	Repo     string   `json:"repo"`
	Title    string   `json:"title"`
	Criteria []string `json:"criteria,omitempty"`
}

// SplitContract is the surface the producer's part produces and the other
// parts consume, where its contract is kept, and what it says.
type SplitContract struct {
	Surface  string `json:"surface"`
	Producer string `json:"producer"`
	Path     string `json:"path,omitempty"`
	Text     string `json:"text"`
	// Paths are the producer's code the surface covers, when the architect
	// names them; the contract file alone would make it documentation,
	// which no ticket holds alone.
	Paths []string `json:"paths,omitempty"`
}

// Ref is the contract's surface as the consumers name it, repo:name.
func (c SplitContract) Ref() string { return store.SurfaceRef(c.Producer, c.Surface) }

// Shown is the split as a person reads it: its parts and their repos, and
// the contract between them.
func (s Split) Shown() string {
	parts := make([]string, len(s.Parts))
	for i, pt := range s.Parts {
		parts[i] = fmt.Sprintf("%s (%s)", pt.Key, pt.Repo)
	}
	return fmt.Sprintf("%s split into %s, contract %s (%s) produced by %s: %s",
		s.Key, joinAnd(parts), s.Contract.Ref(), s.Contract.Path, s.producerKey(), s.Reason)
}

func (s Split) producerKey() string {
	for _, pt := range s.Parts {
		if pt.Repo == s.Contract.Producer {
			return pt.Key
		}
	}
	return ""
}

func joinAnd(items []string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

type splitPartReply struct {
	Repo     string   `json:"repo"`
	Title    string   `json:"title"`
	Criteria []string `json:"criteria"`
}

type splitReplyBody struct {
	Parts    []splitPartReply `json:"parts"`
	Contract SplitContract    `json:"contract"`
	Reason   string           `json:"reason"`
}

// checkSplit refuses a split the planner cannot file: fewer than two parts,
// a repo the plan does not hold or named twice, a part with no title or
// criteria, or a contract with no surface, text or producing part.
func checkSplit(r splitReplyBody, repos []string) error {
	if len(r.Parts) < 2 {
		return errors.New("a split needs at least two parts, one per repo")
	}
	var seen []string
	for i, pt := range r.Parts {
		switch {
		case !slices.Contains(repos, pt.Repo):
			return fmt.Errorf("part %d: repo %q is not one of %s", i+1, pt.Repo, strings.Join(repos, ", "))
		case slices.Contains(seen, pt.Repo):
			return fmt.Errorf("part %d: repo %s is named twice; give one part per repo", i+1, pt.Repo)
		case strings.TrimSpace(pt.Title) == "" || strings.ContainsAny(pt.Title, "\r\n"):
			return fmt.Errorf("part %d: the title must be one non-blank line", i+1)
		case len(pt.Criteria) == 0 || slices.ContainsFunc(pt.Criteria, func(c string) bool { return strings.TrimSpace(c) == "" }):
			return fmt.Errorf("part %d: give its acceptance criteria, none blank", i+1)
		}
		seen = append(seen, pt.Repo)
	}
	c := r.Contract
	switch {
	case strings.TrimSpace(c.Surface) == "" || strings.ContainsAny(c.Surface, ": \t\r\n"):
		return errors.New("contract: the surface must be a name with no repo, colon or spaces")
	case !slices.Contains(seen, c.Producer):
		return fmt.Errorf("contract: the producer %q is not the repo of one of the parts", c.Producer)
	case strings.TrimSpace(c.Text) == "":
		return errors.New("contract: give its text (types, endpoints, schema, error cases)")
	case strings.TrimSpace(r.Reason) == "":
		return errors.New("the reply gives no reason")
	}
	return nil
}

// proposeSplit asks how ticket t, which needs changes in more than one of
// repos, is split into one ticket per repo, and the contract between the
// parts. The parts come back producer first.
func (a *Architect) proposeSplit(ctx context.Context, t Ticket, repos []Repo, why string) (splitReplyBody, error) {
	names := make([]string, len(repos))
	for i, r := range repos {
		names[i] = r.GitHubRepo
	}
	question := fmt.Sprintf("How should %s %s?", t.Key, splitQuestionText)
	body := fmt.Sprintf("%s\n\nTicket %s: %s\n%s\n\nYou found it needs changes in more than one repo: %s\n\n%s\n"+
		"Give one part per repo that must change, each with a title and its own acceptance criteria, which together keep "+
		"every criterion of the ticket. Name the contract between them: the surface one part produces (an API, schema or "+
		"event) and the others consume, the repo that produces it, and its text (types, endpoints, schema, error cases). "+
		"The consumers build against it once the producer freezes it. path is where the producer keeps it; leave it empty "+
		"for docs/contracts/<surface>.md. paths are the producer's code the surface covers, as globs, if you can name them.",
		question, t.Key, t.Title, t.Description, why, repoList(repos))
	var got splitReplyBody
	_, err := a.ask(ctx, ask{
		kind:     store.DecisionPlan,
		question: question,
		body:     body,
		format: `{"parts": [{"repo": "owner/name", "title": "...", "criteria": ["..."]}], ` +
			`"contract": {"surface": "area.name", "producer": "owner/name", "path": "", "text": "...", "paths": []}, "reason": "<one or two sentences>"}`,
		tickets: []string{t.Key},
		holds:   t.Key,
		check: func(text string) (string, string, error) {
			var r splitReplyBody
			if err := decodeStrict(text, &r); err != nil {
				return "", "", err
			}
			if err := checkSplit(r, names); err != nil {
				return "", "", err
			}
			r.Contract.Path = cmp.Or(strings.TrimSpace(r.Contract.Path), "docs/contracts/"+r.Contract.Surface+".md")
			slices.SortStableFunc(r.Parts, func(x, y splitPartReply) int {
				return boolRank(x.Repo != r.Contract.Producer) - boolRank(y.Repo != r.Contract.Producer)
			})
			got = r
			parts := make([]string, len(r.Parts))
			for i, pt := range r.Parts {
				parts[i] = pt.Repo + ": " + pt.Title
			}
			return fmt.Sprintf("split into %s; contract %s", strings.Join(parts, "; "), r.Contract.Ref()), r.Reason, nil
		},
	})
	return got, err
}

// split has the architect split t across the plan's repos, files each part
// through the tracker, producer first, related to t, comments on t, and
// records the split. It returns the parts to plan. A split the architect
// cannot give, or one the tracker cannot file, is returned as a HeldTicket
// saying why, naming any part already filed.
func (p *Planner) split(ctx context.Context, t Ticket, why string) ([]Ticket, *Split, *HeldTicket, error) {
	r, err := p.arch.proposeSplit(ctx, t, p.repos(), why)
	switch {
	case errors.Is(err, ErrNeedsPerson):
		return nil, nil, &HeldTicket{Key: t.Key, Reason: "the architect found it needs changes in several repos but could not say how to split it, so a person was asked"}, nil
	case err != nil:
		return nil, nil, nil, err
	}
	s := Split{Key: t.Key, Title: t.Title, Reason: r.Reason, Contract: r.Contract}
	var parts []Ticket
	for _, pr := range r.Parts {
		desc := partDescription(t, pr, s)
		tk, err := p.cfg.Filer.Create(ctx, tracker.NewTicket{Team: p.cfg.Team, Project: cmp.Or(t.Project, p.cfg.Epic),
			Status: p.cfg.ReadyState, Title: pr.Title, Description: desc})
		// A ticket made but reading back otherwise exists all the same.
		if err != nil && (tk.Key == "" || !errors.Is(err, tracker.ErrReadBack)) {
			return nil, nil, splitFailed(t.Key, s, fmt.Errorf("file the part for %s: %w", pr.Repo, err)), nil
		}
		s.Parts = append(s.Parts, SplitPart{Key: tk.Key, Repo: pr.Repo, Title: pr.Title, Criteria: pr.Criteria})
		if err := p.cfg.Filer.Link(ctx, t.Key, tk.Key, tracker.LinkRelates); err != nil {
			return nil, nil, splitFailed(t.Key, s, fmt.Errorf("link %s to %s: %w", tk.Key, t.Key, err)), nil
		}
		parts = append(parts, Ticket{Key: tk.Key, Title: pr.Title, Project: t.Project, Repo: pr.Repo, Description: desc,
			RepoWhy: fmt.Sprintf("split from %s: %s", t.Key, r.Reason), DependsOn: t.DependsOn, ClosedBlockers: t.ClosedBlockers})
	}
	if err := p.cfg.Filer.Comment(ctx, t.Key, splitComment(s)); err != nil {
		return nil, nil, splitFailed(t.Key, s, fmt.Errorf("comment on %s: %w", t.Key, err)), nil
	}
	body, err := json.Marshal(s)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("plan: record the split of %s: %w", t.Key, err)
	}
	if _, err := p.graph.AppendEvent(ctx, store.Event{RunID: p.cfg.RunID, Kind: EventTicketSplit, Subject: t.Key, Body: string(body)}); err != nil {
		return nil, nil, nil, fmt.Errorf("plan: record the split of %s: %w", t.Key, err)
	}
	return parts, &s, &HeldTicket{Key: t.Key, Reason: SplitHeld(s)}, nil
}

// splitFailed holds key when filing its split failed, naming the parts
// filed so far, so a person can finish or undo it.
func splitFailed(key string, s Split, err error) *HeldTicket {
	filed := "none"
	if len(s.Parts) > 0 {
		keys := make([]string, len(s.Parts))
		for i, pt := range s.Parts {
			keys[i] = pt.Key
		}
		filed = strings.Join(keys, ", ")
	}
	return &HeldTicket{Key: key, Reason: fmt.Sprintf("the architect split it across repos, but filing the split failed (%v); parts filed: %s", err, filed)}
}

// SplitHeld is why a split ticket is held: its parts are built instead.
func SplitHeld(s Split) string {
	parts := make([]string, len(s.Parts))
	for i, pt := range s.Parts {
		parts[i] = pt.Key + " in " + pt.Repo
	}
	return fmt.Sprintf("split into %s, which are built instead", joinAnd(parts))
}

func splitComment(s Split) string {
	parts := make([]string, len(s.Parts))
	for i, pt := range s.Parts {
		parts[i] = fmt.Sprintf("%s (%s)", pt.Key, pt.Repo)
	}
	return fmt.Sprintf("Split by afm's architect at planning into %s, with the contract %s between them: %s\n\n"+
		"This ticket is not built; its parts are.", joinAnd(parts), s.Contract.Ref(), s.Reason)
}

// partDescription is a part's ticket: its repo, where it came from, the
// contract and its side of it, and its criteria last, so nothing after them
// reads as one.
func partDescription(t Ticket, pr splitPartReply, s Split) string {
	c := s.Contract
	side := fmt.Sprintf("This ticket produces the contract %s, kept at %s, which the split's other parts consume: "+
		"write it first and propose it on the hub.", c.Surface, c.Path)
	if pr.Repo != c.Producer {
		side = fmt.Sprintf("This ticket consumes the contract %s, which %s produces in %s: build against it once it is frozen.",
			c.Ref(), s.producerKey(), c.Producer)
	}
	return fmt.Sprintf("Repo: %s\n\nSplit from %s (%s) at planning: %s\n\n## Contract\n\n%s\n\n%s\n\n## Acceptance criteria\n\n* %s\n",
		pr.Repo, t.Key, t.Title, s.Reason, side, strings.TrimSpace(c.Text), strings.Join(pr.Criteria, "\n* "))
}

// earlierSplits are those of splits, made by an earlier plan, with a part
// among tickets: a plan made again after one was rejected plans the parts
// the original was split into, and keeps the contract between them.
func earlierSplits(splits []Split, tickets []Ticket) []Split {
	var out []Split
	for _, s := range splits {
		if slices.ContainsFunc(s.Parts, func(pt SplitPart) bool {
			return slices.ContainsFunc(tickets, func(t Ticket) bool { return t.Key == pt.Key })
		}) {
			out = append(out, s)
		}
	}
	return out
}

// splitSurfaces are the contracts of splits, each a surface of its
// producer's repo, less those surfaces already has.
func splitSurfaces(surfaces []Surface, splits []Split) []Surface {
	var out []Surface
	for _, s := range splits {
		c := s.Contract
		if slices.ContainsFunc(surfaces, func(x Surface) bool { return x.Repo == c.Producer && x.Name == c.Surface }) {
			continue
		}
		out = append(out, Surface{Repo: c.Producer, Name: c.Surface, Paths: slices.Clone(c.Paths), Contract: c.Path})
	}
	return out
}

// splitEdge is a split part's side of its split's contract, which the
// planner sets rather than asks: own is the surface its repo produces,
// ref the other repo's surface it consumes.
type splitEdge struct{ produces, consumes string }

// splitEdges are each split part's side of its contract, by key.
func splitEdges(splits []Split) map[string]splitEdge {
	out := map[string]splitEdge{}
	for _, s := range splits {
		for _, pt := range s.Parts {
			if pt.Repo == s.Contract.Producer {
				out[pt.Key] = splitEdge{produces: s.Contract.Surface}
			} else {
				out[pt.Key] = splitEdge{consumes: s.Contract.Ref()}
			}
		}
	}
	return out
}

// repoList is the plan's repos as the architect reads them: each with its
// name, clone, what it holds and its stack, as far as they are given.
func repoList(repos []Repo) string {
	var b strings.Builder
	b.WriteString("The run's repos, each cloned where you can read it:\n")
	for _, r := range repos {
		b.WriteString("- " + r.GitHubRepo)
		if r.Name != "" {
			fmt.Fprintf(&b, " (%s)", r.Name)
		}
		fmt.Fprintf(&b, ": %s\n", r.Dir)
		if r.Description != "" {
			fmt.Fprintf(&b, "  Holds: %s\n", r.Description)
		}
		if r.Stack != "" {
			fmt.Fprintf(&b, "  Stack: %s\n", r.Stack)
		}
	}
	return b.String()
}
