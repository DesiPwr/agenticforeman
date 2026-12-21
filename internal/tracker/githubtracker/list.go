package githubtracker

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// perPage is the most GitHub sends in one page.
const perPage = 100

// maxPages bounds a listing, so an answer that never ends cannot hold afm
// for ever: 10,000 items is far past any one listing afm makes.
const maxPages = 100

// listAll reads every page of path, which may hold a query already.
func listAll[T any](ctx context.Context, api API, path string) ([]T, error) {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	var all []T
	for page := 1; page <= maxPages; page++ {
		var batch []T
		p := fmt.Sprintf("%s%sper_page=%d&page=%d", path, sep, perPage, page)
		if err := api.Call(ctx, http.MethodGet, p, nil, &batch); err != nil {
			return nil, missing(err)
		}
		all = append(all, batch...)
		if len(batch) < perPage {
			return all, nil
		}
	}
	return nil, fmt.Errorf("list %s: more than %d pages", path, maxPages)
}

// ListReady sorts the open issues in q.State, with that status's label and
// in q.Project's milestone when set, into ready, blocked and held, by the
// rules every tracker shares; or the issues q picks by key, whatever their
// status. Order is priority, urgent first and none last, then number.
func (t *Tracker) ListReady(ctx context.Context, q tracker.Query) (tracker.ReadySet, error) {
	if err := t.checkTeam(q.Team); err != nil {
		return tracker.ReadySet{}, fmt.Errorf("list %s tickets: %w", q.State, err)
	}
	if q.Keyed() {
		cands, err := t.picked(ctx, q.Keys)
		if err != nil {
			return tracker.ReadySet{}, err
		}
		return tracker.ClassifyKeys(q.Keys, q.State, cands), nil
	}
	issues, err := t.inStatus(ctx, q.State, q.Project)
	if err != nil {
		return tracker.ReadySet{}, fmt.Errorf("list %s tickets in %s: %w", q.State, t.cfg.Repo, err)
	}
	sort.SliceStable(issues, func(i, j int) bool {
		a, b := issues[i], issues[j]
		if ra, rb := rank(priority(a.labelNames())), rank(priority(b.labelNames())); ra != rb {
			return ra < rb
		}
		return a.Number < b.Number
	})
	cands := make([]tracker.Candidate, 0, len(issues))
	for _, is := range issues {
		c, err := t.candidate(ctx, is)
		if err != nil {
			return tracker.ReadySet{}, fmt.Errorf("list %s tickets in %s: %w", q.State, t.cfg.Repo, err)
		}
		cands = append(cands, c)
	}
	return tracker.Classify(cands), nil
}

// inStatus lists the issues in status, in the milestone titled project
// when set. A milestone the repository does not have holds no issues.
func (t *Tracker) inStatus(ctx context.Context, status, project string) ([]issue, error) {
	v := url.Values{}
	reason, closed := t.closes(status)
	if closed {
		v.Set("state", "closed")
	} else {
		v.Set("state", "open")
		v.Set("labels", StatusLabel(status))
	}
	if project != "" {
		m, ok, err := t.milestone(ctx, project)
		if err != nil || !ok {
			return nil, err
		}
		v.Set("milestone", strconv.Itoa(m))
	}
	all, err := listAll[issue](ctx, t.api, t.path("issues?%s", v.Encode()))
	if err != nil {
		return nil, err
	}
	var out []issue
	for _, is := range all {
		if is.PullRequest != nil || (closed && t.closedReason(is) != reason) {
			continue
		}
		out = append(out, is)
	}
	return out, nil
}

func (t *Tracker) closedReason(is issue) string {
	if is.notPlanned() {
		return "not_planned"
	}
	return "completed"
}

// picked reads the tickets keyed, each once, with their status and
// project. A key this tracker does not know, a pull request or an issue not
// there is left out; any other failure fails the list, as a missing blocker
// could make a blocked ticket look ready.
func (t *Tracker) picked(ctx context.Context, keys []string) ([]tracker.Candidate, error) {
	var cands []tracker.Candidate
	seen := map[string]bool{}
	for _, k := range keys {
		if seen[k] {
			continue
		}
		seen[k] = true
		is, err := t.getKey(ctx, k)
		if errors.Is(err, tracker.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("list picked ticket %s: %w", k, err)
		}
		c, err := t.candidate(ctx, is)
		if err != nil {
			return nil, fmt.Errorf("list picked ticket %s: %w", k, err)
		}
		cands = append(cands, c)
	}
	return cands, nil
}

// candidate is an issue with the issues blocking it. GitHub counts each
// issue's blockers, so one with none costs no call.
func (t *Tracker) candidate(ctx context.Context, is issue) (tracker.Candidate, error) {
	c := tracker.Candidate{Ticket: t.toTicket(is)}
	if is.Dependencies != nil && is.Dependencies.TotalBlockedBy == 0 {
		return c, nil
	}
	blockers, err := t.blockedBy(ctx, is.Number)
	if err != nil {
		return tracker.Candidate{}, fmt.Errorf("read %s's blockers: %w", c.Key, err)
	}
	for _, b := range blockers {
		c.Blockers = append(c.Blockers, tracker.Blocker{Key: t.keyOf(b), Done: b.done(), Closed: b.notPlanned()})
	}
	return c, nil
}

func (t *Tracker) blockedBy(ctx context.Context, n int) ([]issue, error) {
	return listAll[issue](ctx, t.api, t.path("issues/%d/dependencies/blocked_by", n))
}

// rank puts "no priority" (0) after low (4), as the other trackers do.
func rank(p int) int {
	if p == 0 {
		return 5
	}
	return p
}
