// Package lineartest is a stand-in for Linear's GraphQL API that counts
// the calls made to it, so tests elsewhere can measure how many calls afm
// spends of Linear's hourly allowance with a real *linear.Client.
package lineartest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/linear"
)

// Server answers the reads of picked tickets: in batches (PickedIssues)
// and one by one (PickedIssue), from Status, each ticket's status by key.
// Any other operation fails the test.
type Server struct {
	t      *testing.T
	mu     sync.Mutex
	status map[string]string
	calls  map[string]int
}

// New starts a server whose tickets are status's keys, in those statuses,
// and returns it with a client of its own.
func New(t *testing.T, status map[string]string) (*Server, *linear.Client) {
	t.Helper()
	s := &Server{t: t, status: status, calls: map[string]int{}}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return s, linear.New(srv.URL, "lin_api_test", srv.Client())
}

// Calls is how many calls the server answered, in all.
func (s *Server) Calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, c := range s.calls {
		n += c
	}
	return n
}

// Ops is how many calls each operation got.
func (s *Server) Ops() map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]int{}
	for k, v := range s.calls {
		out[k] = v
	}
	return out
}

var opName = regexp.MustCompile(`^\s*(?:query|mutation)\s+(\w+)`)

// ServeHTTP answers one GraphQL call.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.t.Errorf("lineartest: decode request: %v", err)
		return
	}
	m := opName.FindStringSubmatch(req.Query)
	if m == nil {
		s.t.Errorf("lineartest: no operation name in %q", req.Query)
		return
	}
	s.mu.Lock()
	s.calls[m[1]]++
	s.mu.Unlock()
	switch m[1] {
	case "PickedIssues":
		_, _ = w.Write([]byte(s.batch(req.Variables)))
	case "PickedIssue":
		key, _ := req.Variables["id"].(string)
		if n, ok := s.node(key); ok {
			_, _ = w.Write([]byte(`{"data":{"issue":` + n + `}}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":{"issue":null},"errors":[{"message":"Entity not found: Issue"}]}`))
	default:
		s.t.Errorf("lineartest: unexpected operation %s", m[1])
		w.WriteHeader(http.StatusTeapot)
	}
}

// batch is a page of 50 of the tickets whose team and number are asked
// for, from the cursor on.
func (s *Server) batch(vars map[string]any) string {
	teams, numbers := list(vars["teams"]), list(vars["numbers"])
	s.mu.Lock()
	keys := make([]string, 0, len(s.status))
	for k := range s.status {
		keys = append(keys, k)
	}
	s.mu.Unlock()
	slices.Sort(keys)
	var match []string
	for _, k := range keys {
		team, num, _ := strings.Cut(k, "-")
		if slices.Contains(teams, team) && slices.Contains(numbers, num) {
			n, _ := s.node(k)
			match = append(match, n)
		}
	}
	start := 0
	if after, ok := vars["after"].(string); ok {
		start, _ = strconv.Atoi(after)
	}
	end := min(start+50, len(match))
	return fmt.Sprintf(`{"data":{"issues":{"nodes":[%s],"pageInfo":{"hasNextPage":%t,"endCursor":"%d"}}}}`,
		strings.Join(match[start:end], ","), end < len(match), end)
}

func (s *Server) node(key string) (string, bool) {
	s.mu.Lock()
	status, ok := s.status[key]
	s.mu.Unlock()
	if !ok {
		return "", false
	}
	_, num, _ := strings.Cut(key, "-")
	return fmt.Sprintf(`{"id":"id-%[1]s","identifier":"%[1]s","title":"%[1]s","url":"https://linear.app/%[1]s",
		"description":"## Acceptance criteria\n* it works","priority":3,"prioritySortOrder":0,"number":%[2]s,
		"state":{"name":%[3]q},"project":{"name":"P"},
		"inverseRelations":{"nodes":[],"pageInfo":{"hasNextPage":false}}}`, key, num, status), true
}

func list(v any) []string {
	xs, _ := v.([]any)
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = fmt.Sprint(x)
	}
	return out
}
