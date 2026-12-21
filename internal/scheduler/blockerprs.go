package scheduler

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// BlockerPRs read, from GitHub, the pull request of a ticket's blocker
// built in another repo, so QA and the architect judge a consumer against
// the producer as merged there, not as a local clone has it. A
// blocker with no pull request in another repo wraps store.ErrNotFound.
type BlockerPRs interface {
	BlockerPR(ctx context.Context, ticket, blocker string) (BlockerPR, error)
}

// BlockerPR is a blocker's pull request as GitHub has it: State is OPEN,
// MERGED or CLOSED, and MergeCommit is set once merged.
type BlockerPR struct {
	Key         string
	Repo        string
	PR          int
	State       string
	MergeCommit string
	URL         string
}

// setLinks keeps the tracker's blocker links of the last listing for
// builds to read.
func (s *Scheduler) setLinks(links map[string][]string) {
	s.linksMu.Lock()
	defer s.linksMu.Unlock()
	s.links = links
}

// blockersOf are key's blockers: its tracker links at the last listing and
// those its plan gave it.
func (s *Scheduler) blockersOf(key string) []string {
	s.linksMu.Lock()
	keys := slices.Clone(s.links[key])
	s.linksMu.Unlock()
	if p := s.planNow(); p != nil {
		keys = append(keys, p.TrackerBlockers(key)...)
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

// blockerStates is the brief on key's blockers in other repos, read from
// GitHub now; empty when it has none or there is no way to read them. A
// blocker that cannot be read is logged and left out: the brief never says
// a merged one is not.
func (s *Scheduler) blockerStates(ctx context.Context, key string, blockers []string) string {
	if s.d.BlockerPRs == nil {
		return ""
	}
	var prs []BlockerPR
	for _, b := range blockers {
		pr, err := s.d.BlockerPRs.BlockerPR(ctx, key, b)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			s.log.Warn("read a blocker's pull request on GitHub", "ticket", key, "blocker", b, "err", err)
			continue
		}
		prs = append(prs, pr)
	}
	return blockersBrief(prs)
}

// blockersBrief tells an agent how GitHub has each blocker's pull request.
func blockersBrief(prs []BlockerPR) string {
	if len(prs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(`
Blockers in other repos, as GitHub has their pull requests now (afm read them there, not from any local clone, which
may not have fetched a merge). A merged one is on its repo's base branch; judge the ticket against it as merged:
`)
	for _, pr := range prs {
		fmt.Fprintf(&b, "- %s (%s): pull request #%d %s", pr.Key, pr.Repo, pr.PR, prState(pr))
		if pr.URL != "" {
			fmt.Fprintf(&b, ", %s", pr.URL)
		}
		b.WriteString("\n")
	}
	return b.String()
}

func prState(pr BlockerPR) string {
	switch pr.State {
	case "MERGED":
		return "merged as " + pr.MergeCommit
	case "CLOSED":
		return "closed without merging"
	}
	return "open, not merged"
}
