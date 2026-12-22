// Command faketracker is the tracker program the commandtracker tests run. It
// keeps its tickets in a JSON file named by -state and answers the command
// tracker contract on stdin and stdout. FAKE_MODE makes it misbehave:
//
//	drop     reports every write done without making it
//	badjson  replies with text that is not JSON
//	fail     writes to stderr and exits 3
//	sleep    sleeps for a minute before answering
//	refuse   replies with an error other than not_found
//	env      replies with its environment as an error message
//	longmessage  replies with an error message of seven lines
//	nostatuses  answers statuses with no list
//	shorten  cuts a created ticket's title to 20 characters, as Jira's limit does
//	nofind   has no find_question method, as a program written before it
//	nocriteria  has no set_criteria method, as a program written before it
//	norequirements  has no set_requirements method, as a program written before it
//	nohistory  has no history method, as a program written before it
//	nohistorylist  answers history with no list
//
// It knows one team, J.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

type ticket struct {
	ID          string   `json:"id"`
	Key         string   `json:"key"`
	Title       string   `json:"title"`
	URL         string   `json:"url"`
	Description string   `json:"description"`
	Priority    int      `json:"priority"`
	Status      string   `json:"status"`
	Project     string   `json:"project,omitempty"`
	Labels      []string `json:"labels"`
	Comments    []string `json:"comments"`
	Blocks      []string `json:"blocks"`
	Related     []string `json:"related"`
	Parent      string   `json:"parent,omitempty"`
	// Assignee is who it is assigned to, "" for nobody, nil for a program
	// that does not say. A ticket is created with its parent's.
	Assignee *string `json:"assignee,omitempty"`
	// History is every move and comment made through this fake, in order;
	// a comment's author is "fake".
	History []activity `json:"history,omitempty"`
}

type activity struct {
	Moved  string `json:"moved,omitempty"`
	Author string `json:"author,omitempty"`
	Body   string `json:"body,omitempty"`
}

type state struct {
	Done    []string  `json:"done"`
	Next    int       `json:"next"`
	Tickets []*ticket `json:"tickets"`
}

type request struct {
	Method string          `json:"method"`
	Args   json.RawMessage `json:"args"`
}

func main() {
	if len(os.Args) != 3 || os.Args[1] != "-state" {
		fmt.Fprintln(os.Stderr, "usage: faketracker -state FILE")
		os.Exit(2)
	}
	path := os.Args[2]
	switch os.Getenv("FAKE_MODE") {
	case "badjson":
		fmt.Println("this is not json")
		fmt.Fprintln(os.Stderr, "line 1\nline 2\nline 3\nline 4\nline 5\nline 6\nlast line")
		return
	case "fail":
		fmt.Fprintln(os.Stderr, "jira said no")
		os.Exit(3)
	case "sleep":
		time.Sleep(time.Minute)
	case "env":
		reply(map[string]any{"error": "env", "message": strings.Join(os.Environ(), " ")})
		return
	case "refuse":
		reply(map[string]any{"error": "forbidden", "message": "token cannot write"})
		return
	case "longmessage":
		msg := "message 1\nmessage 2\nmessage 3\nmessage 4\nmessage 5\nmessage 6\nlast message line"
		reply(map[string]any{"error": "forbidden", "message": msg})
		return
	}
	var req request
	if err := json.NewDecoder(os.Stdin).Decode(&req); err != nil {
		fmt.Fprintln(os.Stderr, "read request:", err)
		os.Exit(2)
	}
	st, err := load(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	out, changed := handle(st, req)
	if changed && os.Getenv("FAKE_MODE") != "drop" {
		if err := save(path, st); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}
	reply(out)
}

func reply(v any) {
	if err := json.NewEncoder(os.Stdout).Encode(v); err != nil {
		os.Exit(2)
	}
}

func load(path string) (*state, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var st state
	return &st, json.Unmarshal(data, &st)
}

func save(path string, st *state) error {
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

func (st *state) find(key string) *ticket {
	for _, t := range st.Tickets {
		if t.Key == key {
			return t
		}
	}
	return nil
}

func notFound(key string) map[string]any {
	return map[string]any{"error": "not_found", "message": "no ticket " + key}
}

type args struct {
	Key          string   `json:"key"`
	Assignee     string   `json:"assignee"`
	Keys         string   `json:"keys"`
	Body         string   `json:"body"`
	Target       string   `json:"target"`
	From         string   `json:"from"`
	To           string   `json:"to"`
	Kind         string   `json:"kind"`
	Team         string   `json:"team"`
	Project      string   `json:"project"`
	State        string   `json:"state"`
	Status       string   `json:"status"`
	Title        string   `json:"title"`
	Description  string   `json:"description"`
	Priority     int      `json:"priority"`
	Labels       []string `json:"labels"`
	Marker       string   `json:"marker"`
	Parent       string   `json:"parent"`
	Criteria     []string `json:"criteria"`
	Requirements []string `json:"requirements"`
}

// handle answers one request and reports whether it changed the state.
func handle(st *state, req request) (any, bool) {
	var a args
	if err := json.Unmarshal(req.Args, &a); err != nil {
		return map[string]any{"error": "bad_request", "message": err.Error()}, false
	}
	switch req.Method {
	case "list_ready":
		return listReady(st, a), false
	case "get":
		t := st.find(a.Key)
		if t == nil {
			return notFound(a.Key), false
		}
		return map[string]any{"ticket": t}, false
	case "comment":
		t := st.find(a.Key)
		if t == nil {
			return notFound(a.Key), false
		}
		t.Comments = append(t.Comments, a.Body)
		t.History = append(t.History, activity{Author: "fake", Body: a.Body})
		return map[string]any{}, true
	case "move_to":
		t := st.find(a.Key)
		if t == nil {
			return notFound(a.Key), false
		}
		t.Status = a.Target
		t.History = append(t.History, activity{Moved: a.Target})
		return map[string]any{}, true
	case "create":
		st.Next++
		key := fmt.Sprintf("J-%d", st.Next)
		title := a.Title
		if os.Getenv("FAKE_MODE") == "shorten" && len(title) > 20 {
			title = title[:20]
		}
		made := &ticket{
			ID: "id-" + key, Key: key, Title: title, URL: "https://jira.example/" + key,
			Description: a.Description, Priority: a.Priority, Status: a.Status, Project: a.Project, Labels: a.Labels,
			Parent: a.Parent,
		}
		if p := st.find(a.Parent); p != nil {
			made.Assignee = p.Assignee
		}
		st.Tickets = append(st.Tickets, made)
		return map[string]any{"key": key}, true
	case "assign":
		if os.Getenv("FAKE_MODE") != "noassign" {
			t := st.find(a.Key)
			if t == nil {
				return notFound(a.Key), false
			}
			t.Assignee = &a.Assignee
			return map[string]any{}, true
		}
	case "set_criteria":
		if os.Getenv("FAKE_MODE") != "nocriteria" {
			return setCriteria(st, a)
		}
	case "set_requirements":
		if os.Getenv("FAKE_MODE") != "norequirements" {
			return setRequirements(st, a)
		}
	case "link":
		return link(st, a)
	case "unlink":
		return unlink(st, a)
	case "find_question":
		if os.Getenv("FAKE_MODE") != "nofind" {
			return findQuestion(st, a), false
		}
	case "history":
		if os.Getenv("FAKE_MODE") != "nohistory" {
			return history(st, a), false
		}
	case "statuses":
		if os.Getenv("FAKE_MODE") == "nostatuses" {
			return map[string]any{}, false
		}
		if a.Team != "J" {
			return map[string]any{"error": "not_found", "message": "no team " + a.Team}, false
		}
		return map[string]any{"statuses": []string{"Todo", "In Progress", "In Review", "Done"}}, false
	}
	return map[string]any{"error": "bad_request", "message": "no method " + req.Method}, false
}

func history(st *state, a args) any {
	t := st.find(a.Key)
	if t == nil {
		return notFound(a.Key)
	}
	if os.Getenv("FAKE_MODE") == "nohistorylist" {
		return map[string]any{}
	}
	return map[string]any{"history": append([]activity{}, t.History...)}
}

func link(st *state, a args) (any, bool) {
	from, to := st.find(a.From), st.find(a.To)
	if from == nil {
		return notFound(a.From), false
	}
	if to == nil {
		return notFound(a.To), false
	}
	if a.Kind == "blocks" {
		from.Blocks = append(from.Blocks, a.To)
	} else {
		from.Related = append(from.Related, a.To)
	}
	return map[string]any{}, true
}

// findQuestion is the first ticket not done, in the project when one is
// named, whose description has the marker's line.
func findQuestion(st *state, a args) any {
	line := "afm marker: " + a.Marker
	for _, t := range st.Tickets {
		if slices.Contains(st.Done, t.Status) || (a.Project != "" && t.Project != a.Project) {
			continue
		}
		if slices.Contains(strings.Split(t.Description, "\n"), line) {
			return map[string]any{"ticket": t}
		}
	}
	return map[string]any{"error": "not_found", "message": "no question marked " + a.Marker}
}

func unlink(st *state, a args) (any, bool) {
	from, to := st.find(a.From), st.find(a.To)
	if from == nil {
		return notFound(a.From), false
	}
	if to == nil {
		return notFound(a.To), false
	}
	drop := func(keys []string, key string) []string {
		return slices.DeleteFunc(keys, func(k string) bool { return k == key })
	}
	if a.Kind == "blocks" {
		from.Blocks = drop(from.Blocks, a.To)
	} else {
		from.Related, to.Related = drop(from.Related, a.To), drop(to.Related, a.From)
	}
	return map[string]any{}, true
}

func listReady(st *state, a args) any {
	type blocker struct {
		Key    string `json:"key"`
		Done   bool   `json:"done"`
		Status string `json:"status"`
	}
	type item struct {
		*ticket
		Blockers []blocker `json:"blockers"`
	}
	items := []item{}
	picked := strings.Split(a.Keys, ",")
	for _, t := range st.Tickets {
		switch {
		case a.Keys != "" && !slices.Contains(picked, t.Key):
			continue
		case a.Keys == "" && (t.Status != a.State || (a.Project != "" && t.Project != a.Project)):
			continue
		}
		it := item{ticket: t}
		for _, other := range st.Tickets {
			if slices.Contains(other.Blocks, t.Key) {
				it.Blockers = append(it.Blockers, blocker{Key: other.Key, Done: slices.Contains(st.Done, other.Status), Status: other.Status})
			}
		}
		items = append(items, it)
	}
	return map[string]any{"tickets": items}
}

// setCriteria writes the list as the description's Acceptance criteria
// section, which this fake keeps last, dropping whatever list was there.
func setCriteria(st *state, a args) (any, bool) {
	t := st.find(a.Key)
	if t == nil {
		return notFound(a.Key), false
	}
	t.Description = tracker.ReplaceCriteria(t.Description, tracker.FormatItems(a.Criteria))
	return map[string]any{}, true
}

func setRequirements(st *state, a args) (any, bool) {
	t := st.find(a.Key)
	if t == nil {
		return notFound(a.Key), false
	}
	t.Description = tracker.ReplaceRequirements(t.Description, a.Requirements)
	return map[string]any{}, true
}
