package githubtracker

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/DesiPwr/agenticforeman/internal/github"
)

// fakeGitHub is GitHub's REST API for one repository, in memory, answering
// the calls the tracker makes. drop makes a write of a route report
// success without landing, and fail makes a route fail, so read-backs and
// errors can be tested.
type fakeGitHub struct {
	mu         sync.Mutex
	repo       string
	issues     map[int]*fakeIssue
	next       int
	nextID     int64
	labels     []string
	milestones []milestone
	comments   []fakeComment
	login      string
	// unassignable are logins GitHub drops from assignees, as one
	// without access to the repository.
	unassignable map[string]bool
	drop         map[string]bool
	fail         map[string]error
	calls        []string
}

type fakeIssue struct {
	id          int64
	number      int
	title       string
	body        string
	state       string
	reason      string
	labels      []string
	assignees   []string
	author      login
	milestone   int
	pr          bool
	parent      int
	blockedBy   []int
	noDepsCount bool
}

type fakeComment struct {
	id    int64
	issue int
	body  string
	user  string
	at    string
}

func newFake() *fakeGitHub {
	return &fakeGitHub{repo: "o/r", issues: map[int]*fakeIssue{}, next: 1, nextID: 1000, login: "operator",
		unassignable: map[string]bool{}, drop: map[string]bool{}, fail: map[string]error{}}
}

// add puts an issue in the repository and returns its number.
func (f *fakeGitHub) add(is fakeIssue) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	is.number, is.id = f.next, f.nextID
	f.next++
	f.nextID++
	if is.state == "" {
		is.state = "open"
	}
	if is.author.Login == "" {
		is.author = login{Login: "author", Type: "User"}
	}
	for _, l := range is.labels {
		if !slices.Contains(f.labels, l) {
			f.labels = append(f.labels, l)
		}
	}
	f.issues[is.number] = &is
	return is.number
}

func (f *fakeGitHub) issue(n int) *fakeIssue {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.issues[n]
}

func (f *fakeGitHub) apiURL(n int) string {
	return fmt.Sprintf("https://api.github.com/repos/%s/issues/%d", f.repo, n)
}

func (f *fakeGitHub) render(is *fakeIssue) map[string]any {
	labels := []map[string]string{}
	for _, l := range is.labels {
		labels = append(labels, map[string]string{"name": l})
	}
	assignees := []map[string]string{}
	for _, a := range is.assignees {
		assignees = append(assignees, map[string]string{"login": a, "type": "User"})
	}
	out := map[string]any{
		"id": is.id, "number": is.number, "title": is.title, "body": is.body, "state": is.state,
		"html_url": fmt.Sprintf("https://github.com/%s/issues/%d", f.repo, is.number), "repository_url": "https://api.github.com/repos/" + f.repo,
		"labels": labels, "assignees": assignees, "user": is.author, "parent_issue_url": nil, "state_reason": nil,
	}
	if is.reason != "" {
		out["state_reason"] = is.reason
	}
	if is.parent != 0 {
		out["parent_issue_url"] = f.apiURL(is.parent)
	}
	if is.pr {
		out["pull_request"] = map[string]string{"url": "x"}
	}
	if !is.noDepsCount {
		out["issue_dependencies_summary"] = map[string]int{"total_blocked_by": len(is.blockedBy)}
	}
	for _, m := range f.milestones {
		if m.Number == is.milestone && m.Number != 0 {
			out["milestone"] = map[string]any{"number": m.Number, "title": m.Title}
		}
	}
	return out
}

// Call answers one request.
func (f *fakeGitHub) Call(_ context.Context, method, path string, in, out any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, method+" "+path)
	var body map[string]any
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("fake: encode: %w", err)
		}
		if err := json.Unmarshal(b, &body); err != nil {
			return fmt.Errorf("fake: decode: %w", err)
		}
	}
	p, rawQuery, _ := strings.Cut(path, "?")
	q, _ := url.ParseQuery(rawQuery)
	answer, route, err := f.answer(method, p, q, body)
	if err != nil {
		return err
	}
	if e, ok := f.fail[route]; ok {
		return e
	}
	if out == nil || answer == nil {
		return nil
	}
	b, err := json.Marshal(answer)
	if err != nil {
		return fmt.Errorf("fake: encode: %w", err)
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("fake: decode: %w", err)
	}
	return nil
}

var errNotFound = fmt.Errorf("gh api: %w", github.ErrNotFound)

func (f *fakeGitHub) answer(method, p string, q url.Values, body map[string]any) (any, string, error) {
	if p == "user" {
		return map[string]string{"login": f.login}, "GET user", nil
	}
	if p == "repos/"+f.repo && method == "GET" {
		return map[string]string{"full_name": f.repo}, "GET repo", nil
	}
	rest, ok := strings.CutPrefix(p, "repos/"+f.repo+"/")
	if !ok {
		return nil, "", errNotFound
	}
	segs := strings.Split(rest, "/")
	route := method + " " + routeName(segs)
	if e, ok := f.fail[route]; ok {
		return nil, route, e
	}
	write := method != "GET" && f.drop[route]
	a, err := f.serve(method, segs, q, body, write)
	return a, route, err
}

// routeName names a path by its fixed parts, as "issues/comments" or
// "issues/dependencies/blocked_by".
func routeName(segs []string) string {
	var named []string
	for _, s := range segs {
		if _, err := strconv.Atoi(s); err != nil {
			named = append(named, s)
		}
	}
	if len(named) == 1 && len(segs) == 2 {
		return named[0] + "/n"
	}
	return strings.Join(named, "/")
}

func (f *fakeGitHub) serve(method string, segs []string, q url.Values, body map[string]any, dropped bool) (any, error) {
	switch {
	case segs[0] == "labels":
		return f.serveLabels(method, q, body, dropped)
	case segs[0] == "milestones":
		return f.serveMilestones(method, q, body, dropped)
	case len(segs) == 1:
		return f.serveIssues(method, q, body, dropped)
	case segs[1] == "comments":
		return f.serveComment(method, segs[2], dropped)
	}
	n, err := strconv.Atoi(segs[1])
	if err != nil {
		return nil, errNotFound
	}
	is := f.issues[n]
	if is == nil {
		return nil, errNotFound
	}
	switch {
	case len(segs) == 2 && method == "GET":
		return f.render(is), nil
	case len(segs) == 2 && method == "PATCH":
		if !dropped {
			f.patch(is, body)
		}
		return f.render(is), nil
	case segs[2] == "comments":
		return f.serveComments(method, is, q, body, dropped)
	case segs[2] == "dependencies":
		return f.serveDeps(method, is, segs, q, body, dropped)
	case segs[2] == "sub_issues" && method == "POST":
		child := f.byID(int64(body["sub_issue_id"].(float64)))
		if child == nil {
			return nil, errNotFound
		}
		if !dropped {
			child.parent = is.number
		}
		return f.render(is), nil
	}
	return nil, fmt.Errorf("fake GitHub: no route %s %v", method, segs)
}

func (f *fakeGitHub) byID(id int64) *fakeIssue {
	for _, is := range f.issues {
		if is.id == id {
			return is
		}
	}
	return nil
}

func strs(v any) []string {
	var out []string
	for _, s := range v.([]any) {
		out = append(out, s.(string))
	}
	return out
}

func (f *fakeGitHub) patch(is *fakeIssue, body map[string]any) {
	if v, ok := body["body"]; ok {
		is.body = v.(string)
	}
	if v, ok := body["state"]; ok {
		is.state = v.(string)
		if is.state == "open" {
			is.reason = ""
		}
	}
	if v, ok := body["state_reason"]; ok && is.state == "closed" {
		is.reason = v.(string)
	}
	if v, ok := body["labels"]; ok {
		is.labels = strs(v)
	}
	if v, ok := body["assignees"]; ok {
		is.assignees = slices.DeleteFunc(strs(v), func(l string) bool { return f.unassignable[l] })
	}
}

func page[T any](all []T, q url.Values) []T {
	per, _ := strconv.Atoi(q.Get("per_page"))
	if per == 0 {
		per = 30
	}
	pg, _ := strconv.Atoi(q.Get("page"))
	if pg == 0 {
		pg = 1
	}
	start := min((pg-1)*per, len(all))
	end := min(start+per, len(all))
	return all[start:end]
}

func (f *fakeGitHub) serveIssues(method string, q url.Values, body map[string]any, dropped bool) (any, error) {
	if method == "POST" {
		return f.createIssue(body, dropped), nil
	}
	var nums []int
	for n := range f.issues {
		nums = append(nums, n)
	}
	sort.Ints(nums)
	if q.Get("direction") != "asc" {
		slices.Reverse(nums)
	}
	var all []map[string]any
	for _, n := range nums {
		if is := f.issues[n]; matches(is, q) {
			all = append(all, f.render(is))
		}
	}
	return page(all, q), nil
}

func matches(is *fakeIssue, q url.Values) bool {
	st, l, m := q.Get("state"), q.Get("labels"), q.Get("milestone")
	return (st == "all" || st == is.state) && (l == "" || slices.Contains(is.labels, l)) && (m == "" || m == strconv.Itoa(is.milestone))
}

func (f *fakeGitHub) createIssue(body map[string]any, dropped bool) map[string]any {
	is := fakeIssue{title: body["title"].(string), state: "open", author: login{Login: f.login, Type: "User"}}
	is.body, _ = body["body"].(string)
	if v, ok := body["labels"]; ok && v != nil {
		is.labels = strs(v)
	}
	if v, ok := body["milestone"].(float64); ok {
		is.milestone = int(v)
	}
	is.number, is.id = f.next, f.nextID
	f.next++
	f.nextID++
	if !dropped {
		f.issues[is.number] = &is
	}
	return f.render(&is)
}

func (f *fakeGitHub) serveLabels(method string, q url.Values, body map[string]any, dropped bool) (any, error) {
	if method == "POST" {
		if !dropped {
			f.labels = append(f.labels, body["name"].(string))
		}
		return map[string]any{"name": body["name"]}, nil
	}
	var all []map[string]string
	for _, l := range f.labels {
		all = append(all, map[string]string{"name": l})
	}
	return page(all, q), nil
}

func (f *fakeGitHub) serveMilestones(method string, q url.Values, body map[string]any, dropped bool) (any, error) {
	if method == "POST" {
		m := milestone{Number: len(f.milestones) + 1, Title: body["title"].(string)}
		if !dropped {
			f.milestones = append(f.milestones, m)
		}
		return m, nil
	}
	return page(f.milestones, q), nil
}

func (f *fakeGitHub) renderComment(c fakeComment) map[string]any {
	out := map[string]any{"id": c.id, "body": c.body, "issue_url": f.apiURL(c.issue), "user": map[string]string{"login": c.user}}
	if c.at != "" {
		out["created_at"] = c.at
	}
	return out
}

func (f *fakeGitHub) serveComment(method, id string, dropped bool) (any, error) {
	n, _ := strconv.ParseInt(id, 10, 64)
	i := slices.IndexFunc(f.comments, func(c fakeComment) bool { return c.id == n })
	if i < 0 {
		return nil, errNotFound
	}
	if method == "DELETE" {
		if !dropped {
			f.comments = slices.Delete(f.comments, i, i+1)
		}
		return nil, nil
	}
	return f.renderComment(f.comments[i]), nil
}

func (f *fakeGitHub) serveComments(method string, is *fakeIssue, q url.Values, body map[string]any, dropped bool) (any, error) {
	if method == "POST" {
		c := fakeComment{id: f.nextID, issue: is.number, body: body["body"].(string), user: f.login}
		f.nextID++
		if !dropped {
			f.comments = append(f.comments, c)
		}
		return f.renderComment(c), nil
	}
	var all []map[string]any
	for _, c := range f.comments {
		if c.issue == is.number {
			all = append(all, f.renderComment(c))
		}
	}
	return page(all, q), nil
}

func (f *fakeGitHub) serveDeps(method string, is *fakeIssue, segs []string, q url.Values, body map[string]any, dropped bool) (any, error) {
	switch method {
	case "POST":
		b := f.byID(int64(body["issue_id"].(float64)))
		if b == nil {
			return nil, errNotFound
		}
		if !dropped {
			is.blockedBy = append(is.blockedBy, b.number)
		}
		return f.render(is), nil
	case "DELETE":
		id, _ := strconv.ParseInt(segs[len(segs)-1], 10, 64)
		if b := f.byID(id); b != nil && !dropped {
			is.blockedBy = slices.DeleteFunc(is.blockedBy, func(n int) bool { return n == b.number })
		}
		return f.render(is), nil
	}
	var all []map[string]any
	for _, n := range is.blockedBy {
		all = append(all, f.render(f.issues[n]))
	}
	return page(all, q), nil
}

// count is how many calls were made of method and path's start.
func (f *fakeGitHub) count(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}
