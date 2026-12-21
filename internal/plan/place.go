package plan

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// How sure the architect is of a ticket's repo. Unsure puts it to a person.
const (
	placeSure   = "sure"
	placeUnsure = "unsure"
)

// place puts each ticket that names no repo in one of a multi-repo plan's
// repos: the one repo holding paths the ticket names, else the one the
// architect picks from the ticket and the repos. A ticket the architect
// cannot place with confidence is held, and put to a person with the repos
// as options and its pick recommended; the rest are returned placed.
// With canSplit and a Filer, a ticket the architect finds needs changes in
// several repos is split into one ticket per repo: the parts are returned
// placed, the split ticket held, and the split itself in splits.
// Each ticket returned placed is recorded as a ticket_routed event on it.
func (p *Planner) place(ctx context.Context, tickets []Ticket, canSplit bool) ([]Ticket, []HeldTicket, []Split, error) {
	if !p.multi() {
		return tickets, nil, nil, nil
	}
	canSplit = canSplit && p.cfg.Filer != nil
	out := make([]Ticket, 0, len(tickets))
	var held []HeldTicket
	var splits []Split
	for _, t := range tickets {
		if t.Repo != "" {
			out = append(out, t)
			continue
		}
		evidence := p.pathEvidence(t)
		if repo, why, ok := settled(evidence); ok {
			t.Repo, t.RepoWhy = repo, why
			out = append(out, t)
			continue
		}
		repo, why, err := p.askRepo(ctx, t, evidence, canSplit)
		var unsure unsureRepo
		switch {
		case errors.As(err, &unsure):
			held = append(held, HeldTicket{Key: t.Key, Reason: unsure.Error()})
			continue
		case errors.Is(err, ErrNeedsPerson):
			held = append(held, HeldTicket{Key: t.Key, Reason: "the architect could not tell which repo it is built in, so a person was asked"})
			continue
		case err != nil:
			return nil, nil, nil, err
		case repo == placeSplit:
			parts, s, h, err := p.split(ctx, t, why)
			if err != nil {
				return nil, nil, nil, err
			}
			out = append(out, parts...)
			held = append(held, *h)
			if s != nil {
				splits = append(splits, *s)
			}
			continue
		}
		t.Repo, t.RepoWhy = repo, why
		out = append(out, t)
	}
	return out, held, splits, p.routedAll(ctx, out)
}

// pathHolders is a path a ticket names and the repos that have it.
type pathHolders struct {
	path    string
	holders []string
}

// pathEvidence is, for each path t names, which of the plan's repos have
// it in their clone.
func (p *Planner) pathEvidence(t Ticket) []pathHolders {
	var out []pathHolders
	for _, path := range namedPaths(t.Title + "\n" + t.Description) {
		ph := pathHolders{path: path}
		for _, r := range p.repos() {
			if _, err := os.Stat(filepath.Join(r.Dir, filepath.FromSlash(path))); err == nil {
				ph.holders = append(ph.holders, r.GitHubRepo)
			}
		}
		out = append(out, ph)
	}
	return out
}

// settled is the one repo holding paths no other repo holds, and why, when
// exactly one repo does. Paths several repos hold say nothing.
func settled(evidence []pathHolders) (string, string, bool) {
	var repo string
	var paths []string
	for _, ph := range evidence {
		if len(ph.holders) != 1 {
			continue
		}
		if repo != "" && ph.holders[0] != repo {
			return "", "", false
		}
		repo = ph.holders[0]
		paths = append(paths, ph.path)
	}
	if repo == "" {
		return "", "", false
	}
	return repo, fmt.Sprintf("names %s, which only %s has", strings.Join(paths, ", "), repo), true
}

// namedPaths are the repo paths text names, such as
// convoy/internal/modules/enrichorder: each word with a slash, stripped of
// quoting and punctuation, cut before any glob. URLs are not paths.
func namedPaths(text string) []string {
	var out []string
	for _, w := range strings.Fields(text) {
		w = strings.Trim(w, "`'\"()[]{}<>,.;:!?")
		if strings.Contains(w, "://") || strings.Contains(w, "..") {
			continue
		}
		w, _, _ = strings.Cut(w, "*")
		w = strings.Trim(strings.TrimPrefix(w, "./"), "/")
		if strings.Contains(w, "/") && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}

// unsureRepo is a ticket the architect could not place with confidence,
// put to a person.
type unsureRepo struct {
	repo, reason string
	decision     int64
}

func (u unsureRepo) Error() string {
	return fmt.Sprintf("the architect could not tell which repo it is built in (it recommends %s: %s), so a person was asked (decision %d); "+
		"answer it, or set its repo on the plan page", u.repo, u.reason, u.decision)
}

// askRepo asks the architect which repo t is built in. An unsure pick is
// filed for a person and returned as an unsureRepo. With canSplit the
// architect may answer placeSplit instead of a repo, whatever its
// confidence: the split it then proposes is checked and shown with the plan.
func (p *Planner) askRepo(ctx context.Context, t Ticket, evidence []pathHolders, canSplit bool) (string, string, error) {
	repos := p.repoNames()
	options := repos
	if canSplit {
		options = append(slices.Clone(repos), placeSplit)
	}
	ans, err := p.arch.Decide(ctx, Question{
		Text:    fmt.Sprintf("%s %s built in?", placeQuestionText, t.Key),
		Context: p.placeContext(t, evidence, canSplit),
		Tickets: []string{t.Key},
		Choices: []Choice{{Name: "repo", Options: options}, {Name: "confidence", Options: []string{placeSure, placeUnsure}}},
		Holds:   t.Key,
	})
	if err != nil {
		return "", "", err
	}
	repo := ans.Choices["repo"]
	if ans.Choices["confidence"] == placeSure || repo == placeSplit {
		return repo, ans.Reason, nil
	}
	options = decisionOptions(repos, repo)
	d, err := decision.File(ctx, p.graph, store.PersonDecision{RunID: p.cfg.RunID, Asker: hub.RoleArchitect,
		Question: repoQuestion(t.Key), Tickets: []string{t.Key}, Hold: []string{t.Key},
		Options: options, Recommended: slices.Index(options, repo) + 1, Reason: ans.Reason})
	if err != nil {
		return "", "", fmt.Errorf("plan: ask which repo %s is built in: %w", t.Key, err)
	}
	return "", "", unsureRepo{repo: repo, reason: ans.Reason, decision: d.ID}
}

const placeQuestionText = "Which of the run's repos is"

// repoQuestion is the question a person is asked when the architect cannot
// place key.
func repoQuestion(key string) string { return fmt.Sprintf("Which repo is %s built in?", key) }

// RepoQuestionTicket is the ticket d asks the repo of, when d is the
// architect's question placing one ticket, whose options are repos.
func RepoQuestionTicket(d store.PersonDecision) (string, bool) {
	if d.Asker != hub.RoleArchitect || len(d.Hold) != 1 || d.Question != repoQuestion(d.Hold[0]) {
		return "", false
	}
	return d.Hold[0], true
}

// repoNames are the plan's repos, owner/name, the run's own first.
func (p *Planner) repoNames() []string {
	var out []string
	for _, r := range p.repos() {
		out = append(out, r.GitHubRepo)
	}
	return out
}

// decisionOptions are the repos a person may pick from: every one, or when
// there are more than a decision offers, the recommended one and the first
// others.
func decisionOptions(repos []string, recommended string) []string {
	if len(repos) <= store.MaxDecisionOptions {
		return repos
	}
	out := []string{recommended}
	for _, r := range repos {
		if len(out) < store.MaxDecisionOptions && r != recommended {
			out = append(out, r)
		}
	}
	return out
}

// placeContext is what the architect is told to place t: the ticket, each
// repo's clone, what it holds and its stack, and which of them hold the
// paths it names.
func (p *Planner) placeContext(t Ticket, evidence []pathHolders, canSplit bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Ticket %s: %s\n%s\n\n%s", t.Key, t.Title, t.Description, repoList(p.repos()))
	if len(evidence) > 0 {
		b.WriteString("\nPaths the ticket names:\n")
		for _, ph := range evidence {
			fmt.Fprintf(&b, "- %s: %s\n", ph.path, holdersText(ph.holders))
		}
	}
	b.WriteString("\nRead the repos to find which one has the code this ticket changes: the paths, modules and features it names, " +
		"and what exists in each. Answer confidence sure only when the repos settle it; unsure puts the choice to a person, " +
		"with your pick recommended. In reason say what settled it, such as \"changes billing/internal/modules/invoices, " +
		"which only o/billing-service has\". Weigh its criteria against what each repo holds.")
	if canSplit {
		b.WriteString(" Answer repo split only when its criteria need changes in more than one repo, such as an API " +
			"and the page that shows it: it is then split into one ticket per repo, with a contract between them.")
	}
	return b.String()
}

func holdersText(holders []string) string {
	switch len(holders) {
	case 0:
		return "no repo has it"
	case 1:
		return "only " + holders[0] + " has it"
	case 2:
		return "both " + holders[0] + " and " + holders[1] + " have it"
	}
	return strings.Join(holders[:len(holders)-1], ", ") + " and " + holders[len(holders)-1] + " have it"
}
