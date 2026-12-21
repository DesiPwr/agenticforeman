package githubtracker

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// issue is an issue as GitHub's REST API sends it, with the fields afm reads.
type issue struct {
	ID            int64   `json:"id"`
	Number        int     `json:"number"`
	Title         string  `json:"title"`
	Body          *string `json:"body"`
	HTMLURL       string  `json:"html_url"`
	RepositoryURL string  `json:"repository_url"`
	State         string  `json:"state"`
	StateReason   *string `json:"state_reason"`
	Labels        []struct {
		Name string `json:"name"`
	} `json:"labels"`
	Assignees []login `json:"assignees"`
	User      *login  `json:"user"`
	Milestone *struct {
		Number int    `json:"number"`
		Title  string `json:"title"`
	} `json:"milestone"`
	// PullRequest is set on a pull request, which the issues API also lists.
	PullRequest    any     `json:"pull_request"`
	ParentIssueURL *string `json:"parent_issue_url"`
	Dependencies   *struct {
		TotalBlockedBy int `json:"total_blocked_by"`
	} `json:"issue_dependencies_summary"`
}

type login struct {
	Login string `json:"login"`
	Type  string `json:"type"`
}

// body is the issue's Markdown, its line ends made "\n": a body edited in
// GitHub's web form comes back with "\r\n".
func (is issue) body() string {
	if is.Body == nil {
		return ""
	}
	return strings.ReplaceAll(*is.Body, "\r\n", "\n")
}

func (is issue) labelNames() []string {
	names := make([]string, 0, len(is.Labels))
	for _, l := range is.Labels {
		names = append(names, l.Name)
	}
	return names
}

func (is issue) closedAs() string {
	if is.StateReason == nil {
		return ""
	}
	return *is.StateReason
}

// notPlanned reports whether a closed issue was closed without its work done.
func (is issue) notPlanned() bool {
	r := is.closedAs()
	return is.State == "closed" && (r == "not_planned" || r == "duplicate")
}

// done reports whether an issue was closed with its work done. An issue
// closed before GitHub kept a reason has none, and counts as done.
func (is issue) done() bool { return is.State == "closed" && !is.notPlanned() }

// getIssue reads issue number n. A pull request, or an issue that is not
// there, matches no ticket.
func (t *Tracker) getIssue(ctx context.Context, n int) (issue, error) {
	var is issue
	if err := t.api.Call(ctx, http.MethodGet, t.path("issues/%d", n), nil, &is); err != nil {
		return issue{}, fmt.Errorf("read %s: %w", t.Key(n), missing(err))
	}
	if is.PullRequest != nil {
		return issue{}, fmt.Errorf("read %s: #%d is a pull request, not an issue: %w", t.Key(n), n, tracker.ErrNotFound)
	}
	return is, nil
}

// getKey is getIssue by ticket key.
func (t *Tracker) getKey(ctx context.Context, key string) (issue, error) {
	n, err := t.Number(key)
	if err != nil {
		return issue{}, err
	}
	return t.getIssue(ctx, n)
}

// missing makes GitHub's 404 the tracker's not found.
func missing(err error) error {
	if errors.Is(err, github.ErrNotFound) && !errors.Is(err, tracker.ErrNotFound) {
		return fmt.Errorf("%w: %w", tracker.ErrNotFound, err)
	}
	return err
}

// Get fetches one ticket.
func (t *Tracker) Get(ctx context.Context, key string) (tracker.Ticket, error) {
	is, err := t.getKey(ctx, key)
	if err != nil {
		return tracker.Ticket{}, fmt.Errorf("get: %w", err)
	}
	return t.toTicket(is), nil
}

func (t *Tracker) toTicket(is issue) tracker.Ticket {
	tk := tracker.Ticket{
		ID: strconv.FormatInt(is.ID, 10), Key: t.Key(is.Number), Title: is.Title, URL: is.HTMLURL,
		Description: is.body(), Priority: priority(is.labelNames()), Status: t.status(is),
		Labels: is.labelNames(), Parent: t.parentKey(is), Unassigned: len(is.Assignees) == 0,
	}
	if is.Milestone != nil {
		tk.Project = is.Milestone.Title
	}
	if len(is.Assignees) > 0 {
		tk.Assignee = is.Assignees[0].Login
	}
	return tk
}

// status is the status an issue is in: its status label while open, "" for
// an open issue with none; the done status once closed as completed, else
// the first closed status.
func (t *Tracker) status(is issue) string {
	switch {
	case is.notPlanned() && len(t.cfg.Closed) > 0:
		return t.cfg.Closed[0]
	case is.notPlanned():
		return closedFallback
	case is.done():
		return t.cfg.Done
	}
	for _, l := range is.labelNames() {
		if s, ok := strings.CutPrefix(l, StatusLabelPrefix); ok {
			return s
		}
	}
	return ""
}

// priorities are the labels that set a ticket's priority, on afm's scale.
var priorities = map[string]int{"priority: urgent": 1, "priority: high": 2, "priority: medium": 3, "priority: low": 4}

// priority is the most urgent priority label's, 0 when there is none.
func priority(labels []string) int {
	best := 0
	for _, l := range labels {
		if p, ok := priorities[strings.ToLower(strings.TrimSpace(l))]; ok && (best == 0 || p < best) {
			best = p
		}
	}
	return best
}

// PriorityLabel is the label that gives priority p, "" for none.
func PriorityLabel(p int) string {
	for l, n := range priorities {
		if n == p {
			return l
		}
	}
	return ""
}

var issueURL = regexp.MustCompile(`/repos/([^/]+/[^/]+)/issues/(\d+)$`)

// parentKey is the key of an issue's parent, "" when it has none or the
// parent is in another repository, where no key of this tracker names it.
func (t *Tracker) parentKey(is issue) string {
	if is.ParentIssueURL == nil {
		return ""
	}
	return t.keyOfURL(*is.ParentIssueURL)
}

// keyOfURL is the key of the issue an API URL names, "" for one in
// another repository.
func (t *Tracker) keyOfURL(u string) string {
	m := issueURL.FindStringSubmatch(u)
	if m == nil || !strings.EqualFold(m[1], t.cfg.Repo) {
		return ""
	}
	n, err := strconv.Atoi(m[2])
	if err != nil {
		return ""
	}
	return t.Key(n)
}

// keyOf is the key of an issue a dependency list names: this tracker's
// key, or owner/name#number for an issue in another repository.
func (t *Tracker) keyOf(is issue) string {
	_, repo, ok := strings.Cut(is.RepositoryURL, "/repos/")
	if !ok || strings.EqualFold(repo, t.cfg.Repo) {
		return t.Key(is.Number)
	}
	return repo + "#" + strconv.Itoa(is.Number)
}
