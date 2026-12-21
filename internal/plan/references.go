package plan

import (
	"context"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/reference"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// The text of the reference check's two holds, which also tells them apart
// in plans saved before holds were marked (see HeldTicket.Reference).
const (
	unlistedReferenceText = "which the pack does not list as a reference repo"
	uncopiedReferenceText = "afm could not copy its reference repo"
)

// checkReferences holds each ticket that names a repo and ref the pack does
// not list as a reference repo, putting it to a person as the architect's
// question: its builder could not read it. For the rest it makes the
// read-only copies of the listed repos the ticket needs, at the ticket's
// ref, so the architect reads them while it classifies.
func (p *Planner) checkReferences(ctx context.Context, tickets []Ticket) ([]Ticket, []HeldTicket, error) {
	out := make([]Ticket, 0, len(tickets))
	var held []HeldTicket
	for _, t := range tickets {
		wants, unlisted := reference.For(t.Title+"\n"+t.Description, p.cfg.References)
		unlisted = slices.DeleteFunc(unlisted, func(m reference.Mention) bool { return p.isRunRepo(ctx, m) })
		unlisted, err := p.unanswered(ctx, t.Key, unlisted)
		if err != nil {
			return nil, nil, err
		}
		if len(unlisted) > 0 {
			h, err := p.askReference(ctx, t.Key, unlisted)
			if err != nil {
				return nil, nil, err
			}
			held = append(held, h)
			continue
		}
		if err := p.copyReferences(ctx, t.Key, wants); err != nil {
			held = append(held, p.uncopied(t.Key, err))
			continue
		}
		out = append(out, t)
	}
	return out, held, nil
}

// isRunRepo reports whether m names a repo the run builds in, which a
// ticket may name at a ref without it being a reference repo: by its
// owner/name, or as <remote>/<branch> at a ref its clone has, as a bug
// ticket names where QA saw it ("origin/staging at 9cfe996"). That repo is
// already its builder's worktree.
func (p *Planner) isRunRepo(ctx context.Context, m reference.Mention) bool {
	if strings.EqualFold(m.Repo, p.cfg.GitHubRepo) {
		return true
	}
	if slices.ContainsFunc(p.cfg.OtherRepos, func(r Repo) bool { return strings.EqualFold(r.GitHubRepo, m.Repo) }) {
		return true
	}
	dirs := []string{p.cfg.Repo}
	for _, r := range p.cfg.OtherRepos {
		dirs = append(dirs, r.Dir)
	}
	owner, _, _ := strings.Cut(m.Repo, "/")
	return slices.ContainsFunc(dirs, func(dir string) bool { return remoteRefIn(ctx, dir, owner, m.Ref) })
}

// remoteRefIn reports whether the clone at dir has a remote named remote
// and ref resolves to a commit in it. A git failure counts as not.
func remoteRefIn(ctx context.Context, dir, remote, ref string) bool {
	if dir == "" || ref == "" || strings.HasPrefix(ref, "-") {
		return false
	}
	out, err := cloneGit(ctx, dir, "remote")
	if err != nil || !slices.Contains(strings.Fields(string(out)), remote) {
		return false
	}
	_, err = cloneGit(ctx, dir, "cat-file", "-e", ref+"^{commit}")
	return err == nil
}

// cloneGit runs git with args in the clone at dir and returns its output.
func cloneGit(ctx context.Context, dir string, args ...string) ([]byte, error) {
	//nolint:gosec // G204: git with afm's own subcommands in the operator's clone; a ref from a ticket never starts with "-".
	out, err := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		return nil, fmt.Errorf("git %s in %s: %w", strings.Join(args, " "), dir, err)
	}
	return out, nil
}

// unanswered is the mentions of key's unlisted repos that no earlier
// question on key, in any plan or run, was answered "Build without it"
// for: that answer holds for the same mention in every later plan, so a
// ticket whose criteria change is not asked again.
func (p *Planner) unanswered(ctx context.Context, key string, unlisted []reference.Mention) ([]reference.Mention, error) {
	if len(unlisted) == 0 {
		return nil, nil
	}
	ds, err := p.graph.TicketPersonDecisions(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("plan: read %s's reference answers: %w", key, err)
	}
	return slices.DeleteFunc(unlisted, func(m reference.Mention) bool {
		return slices.ContainsFunc(ds, func(d store.PersonDecision) bool { return builtWithout(d, key, mentionText(m)) })
	}), nil
}

// buildWithout is askReference's option, 1-based, that builds the ticket
// without the repos its question names.
const buildWithout = 2

// builtWithout reports whether d is askReference's question on key,
// answered "Build without it", naming mention among its repos.
func builtWithout(d store.PersonDecision, key, mention string) bool {
	if d.State != store.PersonDecisionAnswered || d.Answer != buildWithout {
		return false
	}
	list, ok := strings.CutPrefix(d.Question, key+" reads ")
	if !ok {
		return false
	}
	list, _, ok = strings.Cut(list, ", "+unlistedReferenceText)
	return ok && slices.Contains(strings.Split(list, ", "), mention)
}

// mentionText is how askReference's question names m.
func mentionText(m reference.Mention) string { return m.Repo + " at " + m.Ref }

// askReference files the question for key's unlisted repos and returns the
// ticket held on it.
func (p *Planner) askReference(ctx context.Context, key string, unlisted []reference.Mention) (HeldTicket, error) {
	names := make([]string, len(unlisted))
	for i, m := range unlisted {
		names[i] = mentionText(m)
	}
	list := strings.Join(names, ", ")
	// The pack is the operator's, so the operator decides.
	d, err := decision.File(ctx, p.graph, store.PersonDecision{RunID: p.cfg.RunID, Asker: hub.RoleArchitect, Kind: store.PersonDecisionOperator,
		Question: fmt.Sprintf("%s reads %s, which the pack does not list as a reference repo. How should its builder get it?", key, list),
		Tickets:  []string{key}, Hold: []string{key},
		Options: []string{ // the second is buildWithout
			"Add it to the pack's [[reference]] repos, then answer, and afm gives builders and QA a read-only copy",
			"Build without it: the ticket's criteria do not need it",
		},
		Recommended: 1,
		Reason:      "afm gives agents read-only copies of listed reference repos only; a builder cannot fetch another repo itself.",
	})
	if err != nil {
		return HeldTicket{}, fmt.Errorf("plan: ask about %s's reference repos: %w", key, err)
	}
	return HeldTicket{Key: key, Reference: true, Reason: fmt.Sprintf("it reads %s, %s, so a person was asked (decision %d)",
		list, unlistedReferenceText, d.ID)}, nil
}

// uncopied is the hold of a ticket whose reference copies afm could not
// make, saying when it checked, so a hold after a later check is told
// apart from the first.
func (p *Planner) uncopied(key string, err error) HeldTicket {
	now := time.Now
	if p.cfg.Now != nil {
		now = p.cfg.Now
	}
	return HeldTicket{Key: key, Reference: true, Reason: fmt.Sprintf("%s when it checked at %s: %v", uncopiedReferenceText,
		now().UTC().Format(time.RFC3339), err)}
}

// referencesHold runs the reference check again on t, a ticket held on
// it that is placed again: a person dealt with that hold, by answering its
// question or resuming it, so the check runs again rather than the hold
// being kept. A repo the pack does not list is not asked about
// again, as the person already answered how its builder does without it;
// the listed repos are copied again. held is false once they are, and
// otherwise h holds t with the new check's error and time.
func (p *Planner) referencesHold(ctx context.Context, t Ticket) (h HeldTicket, held bool) {
	wants, _ := reference.For(t.Title+"\n"+t.Description, p.cfg.References)
	if err := p.copyReferences(ctx, t.Key, wants); err != nil {
		return p.uncopied(t.Key, err), true
	}
	return HeldTicket{}, false
}

// copyReferences makes key's reference copies and gives the architect read
// access to them.
func (p *Planner) copyReferences(ctx context.Context, key string, wants []reference.Want) error {
	if p.cfg.ReferenceRoot == "" {
		return nil
	}
	for _, w := range wants {
		c, err := reference.Checkout(ctx, p.cfg.ReferenceRoot, w)
		if err != nil {
			return fmt.Errorf("afm could not copy its reference repo: %w", err)
		}
		if p.refs == nil {
			p.refs = map[string][]reference.Checked{}
		}
		p.refs[key] = append(p.refs[key], c)
		if !slices.Contains(p.arch.cfg.AddDirs, c.Dir) {
			p.arch.cfg.AddDirs = append(p.arch.cfg.AddDirs, c.Dir)
		}
	}
	return nil
}
