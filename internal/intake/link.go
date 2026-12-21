package intake

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
)

// The files linking existing tickets reads and writes, beside the stages'.
const (
	TicketsFile = "tickets.json"
	MappingFile = "mapping.json"
)

// RoleMap is the role the drafting agent runs as when it only links tickets
// that exist already to the clauses they carry.
const RoleMap = "intake-map"

//go:embed prompts/map.md
var mapPrompt string

var (
	// clauseRef is a clause id as drafting writes it, of any version.
	clauseRef = regexp.MustCompile(`([a-z0-9]+(?:-[a-z0-9]+)*)@v[^#\s]+#([0-9A-Za-z][0-9A-Za-z.]*?)\.s(\d+)`)
	// requirementRef is a requirement number named in prose, as
	// "Requirement 4.2", "Req 4.2.1.s2" or "§4.2".
	requirementRef = regexp.MustCompile(`(?i)(?:\b(?:requirements?|reqs?)\.?\s+|§\s*)(\d+(?:\.\d+)*)(?:\.s(\d+))?`)
	// numberItem is a list item that is a requirement number alone.
	numberItem         = regexp.MustCompile(`^\s*(?:[-*+]|\d+[.)])\s+(\d+(?:\.\d+)*)(?:\.s(\d+))?\s*$`)
	headingRef         = regexp.MustCompile(`^#{1,6}\s`)
	requirementsHeader = regexp.MustCompile(`(?i)^#{1,6}\s+requirements\b`)
)

// Referenced are the clauses of document name, among clauses, that a ticket
// description names: by clause id, of this version or another, or by
// requirement number, listed under its Requirements heading or named in
// prose as "Requirement 4.2". A number names every sentence of its
// requirement unless it names one (4.2.s2). They come in document order.
func Referenced(name, desc string, clauses []IndexedClause) []string {
	type ref struct {
		requirement string
		sentence    int // 0 for every sentence
	}
	var refs []ref
	add := func(req, sentence string) {
		n, _ := strconv.Atoi(sentence)
		refs = append(refs, ref{req, n})
	}
	for _, m := range clauseRef.FindAllStringSubmatch(desc, -1) {
		if m[1] == name {
			add(m[2], m[3])
		}
	}
	for _, m := range requirementRef.FindAllStringSubmatch(desc, -1) {
		add(m[1], m[2])
	}
	under := false
	for _, line := range strings.Split(strings.ReplaceAll(desc, "\r\n", "\n"), "\n") {
		if headingRef.MatchString(line) {
			under = requirementsHeader.MatchString(strings.TrimSpace(line))
			continue
		}
		if m := numberItem.FindStringSubmatch(line); under && m != nil {
			add(m[1], m[2])
		}
	}
	var out []string
	for _, c := range clauses {
		if slices.ContainsFunc(refs, func(r ref) bool {
			return r.requirement == c.Requirement && (r.sentence == 0 || r.sentence == c.Sentence)
		}) {
			out = append(out, c.ID)
		}
	}
	return out
}

// TicketText is an existing ticket as the drafting agent reads it.
type TicketText struct {
	Key         string `json:"key"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

// mapping is what the agent writes.
type mapping struct {
	Tickets []struct {
		Ticket  string   `json:"ticket"`
		Clauses []string `json:"clauses"`
	} `json:"tickets"`
}

// MapTickets asks the drafting agent which of j's clauses each of tickets
// carries. It reads the document, its clauses and the tickets and writes
// only its mapping, in the intake directory: it drafts, creates and edits
// nothing. A ticket or clause it names that was not given is left out.
func MapTickets(ctx context.Context, rt Runner, j Job, tickets []TicketText) (map[string][]string, error) {
	if err := prepare(j, MappingFile); err != nil {
		return nil, err
	}
	body, err := json.MarshalIndent(tickets, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("write tickets: %w", err)
	}
	if err := os.WriteFile(filepath.Join(j.Dir, TicketsFile), body, 0o600); err != nil {
		return nil, fmt.Errorf("write tickets: %w", err)
	}
	task := fmt.Sprintf("The intake directory is %s. Document %s version %s, for epic %s. Write %s there.",
		j.Dir, j.Name, j.Version, j.Epic, MappingFile)
	agent := runtime.Agent{Role: RoleMap}
	req := runtime.Request{Dir: j.Repo, Brief: mapPrompt, Prompt: task, Args: stageArgs(j.Dir, false), Agent: agent, Owner: agent}
	if j.OnEvent != nil {
		req.OnEvent = func(ev runtime.Event) { j.OnEvent(RoleMap, ev) }
	}
	if _, err := rt.Start(ctx, req); err != nil {
		return nil, fmt.Errorf("map tickets: %w", err)
	}
	return readMapping(j.Dir, j.Clauses, tickets)
}

// readMapping reads the agent's mapping, keeping only the tickets and
// clauses it was given.
func readMapping(dir string, clauses []IndexedClause, tickets []TicketText) (map[string][]string, error) {
	raw, err := os.ReadFile(filepath.Join(dir, MappingFile)) //nolint:gosec // afm made the directory
	if err != nil {
		return nil, fmt.Errorf("map tickets: %w", err)
	}
	var m mapping
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrMalformed, MappingFile, err)
	}
	out := map[string][]string{}
	for _, t := range m.Tickets {
		if !slices.ContainsFunc(tickets, func(x TicketText) bool { return x.Key == t.Ticket }) {
			continue
		}
		for _, c := range clauses {
			if slices.Contains(t.Clauses, c.ID) && !slices.Contains(out[t.Ticket], c.ID) {
				out[t.Ticket] = append(out[t.Ticket], c.ID)
			}
		}
	}
	return out, nil
}
