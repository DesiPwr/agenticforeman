//go:build epic

package epicflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// The test binary answers as the Claude Code CLI when it runs under the
// name claude: canned turns for each agent afm starts, told apart by their
// brief and prompt. Each call is appended to $EPICFLOW_CLAUDE_DIR/calls.jsonl,
// and a turn it does not know is recorded as unknown, so the test fails
// naming it rather than stalling on a reply afm cannot use.

const claudeDirEnv = "EPICFLOW_CLAUDE_DIR"

// draftSkill is the pack's drafting skill, a plugin of the pack.
const draftSkill = "epicflow:ticket-drafter"

type claudeCall struct {
	Kind   string   `json:"kind"`
	Dir    string   `json:"dir"`
	Args   []string `json:"args,omitempty"`
	Prompt string   `json:"prompt"`
	Reply  string   `json:"reply,omitempty"`
	Err    string   `json:"err,omitempty"`
}

type turn struct {
	args   []string
	brief  string
	prompt string
	dir    string
}

func runFakeClaude(args []string) int {
	if len(args) == 2 && args[0] == "-p" && args[1] == "/usage" {
		fmt.Println("Current week (all models): 3% used · resets Jan 1 at 8am (UTC)")
		return 0
	}
	if len(args) > 0 && (args[0] == "auth" || args[0] == "--version") {
		fmt.Println("2.1.284 (Claude Code)")
		return 0
	}
	in, _ := io.ReadAll(os.Stdin)
	dir, _ := os.Getwd()
	t := turn{args: args, brief: flag(args, "--append-system-prompt"), prompt: string(in), dir: dir}
	kind, reply, err := t.answer()
	call := claudeCall{Kind: kind, Dir: dir, Prompt: head(t.prompt, 600), Reply: head(reply, 300)}
	if kind == "unknown" {
		call.Args = args
		call.Prompt = head(t.prompt, 4000)
	}
	if err != nil {
		call.Err = err.Error()
	}
	appendLine(filepath.Join(os.Getenv(claudeDirEnv), "calls.jsonl"), call)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fake claude:", err)
		return 1
	}
	session := fmt.Sprintf("epicflow-%d", os.Getpid())
	if s := flag(args, "--resume"); s != "" {
		session = s
	}
	for _, line := range []map[string]any{
		{"type": "system", "subtype": "init", "session_id": session},
		{"type": "result", "subtype": "success", "is_error": false, "result": reply, "session_id": session,
			"total_cost_usd": 0, "usage": map[string]int{"input_tokens": 1, "output_tokens": 1}},
	} {
		b, _ := json.Marshal(line)
		fmt.Println(string(b))
	}
	return 0
}

func head(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

func (t turn) answer() (kind, reply string, err error) {
	switch {
	case slices.Contains(t.args, "--resume"):
		return "resume", report("done", "epicflow fake: nothing left to change"), nil
	case strings.Contains(t.brief, "# Requirements review"):
		return "review", "Wrote questions.json.", t.review()
	case strings.Contains(t.prompt, "Write drafts.json"):
		return "draft", "Wrote drafts.json and ledger.json.", t.draft()
	case strings.HasPrefix(t.brief, "You are the builder"):
		r, err := t.build()
		return "builder", r, err
	case strings.HasPrefix(t.brief, "You are QA"):
		return "qa", "Every criterion is met.\n\n```afm-qa\n{\"findings\": []}\n```", nil
	case strings.HasPrefix(t.brief, "You are the reviewer"):
		return "reviewer", "Nothing to fix.\n\n```afm-review\n{\"findings\": []}\n```", nil
	case strings.Contains(t.brief, "You are the architect"):
		return t.architect()
	}
	return "unknown", "epicflow fake: no canned turn for this", nil
}

func report(status, summary string) string {
	return fmt.Sprintf("Done.\n\n```afm-report\n{\"status\": %q, \"summary\": %q}\n```", status, summary)
}

var intakeDir = regexp.MustCompile(`The intake directory is (\S+?)\.\s`)

func (t turn) intakeDir() (string, error) {
	m := intakeDir.FindStringSubmatch(t.prompt)
	if m == nil {
		return "", errors.New("no intake directory in the prompt")
	}
	return m[1], nil
}

type clause struct {
	ID          string            `json:"id"`
	Requirement string            `json:"requirement"`
	Answers     []json.RawMessage `json:"answers"`
}

func (t turn) clauses() (string, []clause, error) {
	dir, err := t.intakeDir()
	if err != nil {
		return "", nil, err
	}
	var cs []clause
	if err := readJSON(filepath.Join(dir, "clauses.json"), &cs); err != nil {
		return "", nil, fmt.Errorf("read clauses: %w", err)
	}
	return dir, cs, nil
}

// review asks one question, about the first clause.
func (t turn) review() error {
	dir, cs, err := t.clauses()
	if err != nil {
		return err
	}
	return writeJSON(filepath.Join(dir, "questions.json"), map[string]any{
		"answered": []any{},
		"questions": []map[string]any{{"id": "Q1", "question": question, "owner": "product",
			"options": []string{"By cursor", "By offset"}, "recommended": 1, "reason": "epicflow fake: the document does not say",
			"clauses": []string{cs[0].ID}}},
	})
}

// draft is the pack's drafting skill: it refuses to draft unless afm runs
// it as the skill, and with the review's answer on its clause.
func (t turn) draft() error {
	if !strings.HasPrefix(strings.TrimSpace(t.prompt), "/"+draftSkill) {
		return errors.New("drafting did not run through the pack's drafting skill")
	}
	dir, cs, err := t.clauses()
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(cs, func(c clause) bool { return len(c.Answers) > 0 }) {
		return errors.New("drafting started without the review question's answer")
	}
	byReq := map[string][]string{}
	for _, c := range cs {
		byReq[c.Requirement] = append(byReq[c.Requirement], c.ID)
	}
	var tickets []map[string]any
	carried := map[string][]string{}
	for _, et := range epicTickets {
		var deps []map[string]string
		for _, d := range et.dependsOn {
			deps = append(deps, map[string]string{"id": d, "reason": ticketByID(d).title + " must merge first"})
		}
		tickets = append(tickets, map[string]any{"id": et.id, "title": et.title, "kind": et.kind, "repo": et.repo, "size": "S",
			"description": descriptionOf(et), "criteria": []string{et.title + " works as the requirement says"},
			"clauses": byReq[et.req], "depends_on": orNone(deps)})
		for _, c := range byReq[et.req] {
			carried[c] = append(carried[c], et.id)
		}
	}
	var ledger []map[string]any
	for _, c := range cs {
		ledger = append(ledger, map[string]any{"clause": c.ID, "status": "carried", "tickets": carried[c.ID]})
	}
	if err := writeJSON(filepath.Join(dir, "drafts.json"), map[string]any{"tickets": tickets}); err != nil {
		return err
	}
	return writeJSON(filepath.Join(dir, "ledger.json"), map[string]any{"clauses": ledger})
}

func orNone(deps []map[string]string) []map[string]string {
	if deps == nil {
		return []map[string]string{}
	}
	return deps
}

// descriptionOf is the description the skill writes for a ticket, which
// the created ticket must carry.
func descriptionOf(et epicTicket) string {
	return fmt.Sprintf("The %s, as the drafting skill writes it (epicflow %s).", et.title, et.id)
}

var builderTicket = regexp.MustCompile(`(?m)^Ticket ([A-Z]+-\d+): (.+)$`)

// build commits one file of the ticket's own in its worktree.
func (t turn) build() (string, error) {
	m := builderTicket.FindStringSubmatch(t.prompt)
	if m == nil {
		return "", errors.New("no ticket in the builder's prompt")
	}
	key := m[1]
	file := filepath.Join("work", strings.ToLower(key)+".md")
	if err := os.MkdirAll(filepath.Join(t.dir, "work"), 0o755); err != nil {
		return "", fmt.Errorf("build %s: %w", key, err)
	}
	if err := os.WriteFile(filepath.Join(t.dir, file), []byte("# "+m[2]+"\n\nBuilt by the epicflow fake.\n"), 0o600); err != nil {
		return "", fmt.Errorf("build %s: %w", key, err)
	}
	for _, args := range [][]string{{"add", file}, {"commit", "-q", "-m", "feat: " + strings.TrimSpace(m[2]) + " (" + key + ")"}} {
		if _, err := gitOut(t.dir, args...); err != nil {
			return "", fmt.Errorf("build %s: %w", key, err)
		}
	}
	return report("done", "built "+key), nil
}

var (
	classifyQ = regexp.MustCompile(`How does ([A-Z]+-\d+) relate to each shared surface`)
	ticketQ   = regexp.MustCompile(`(?m)^Ticket ([A-Z]+-\d+): (.+)$`)
	choiceQ   = regexp.MustCompile(`(?m)^- (surface:\S+): `)
)

// architect answers the question the turn asks, which follows its
// decision records and the hub's state, and those may quote earlier ones.
func (t turn) architect() (kind, reply string, err error) {
	_, q, _ := strings.Cut(t.prompt, "\n# Question\n")
	switch {
	case strings.HasPrefix(q, "Which shared surfaces does this repo have"):
		return "surfaces", t.surfaces(), nil
	case classifyQ.MatchString(q):
		r, err := t.classify()
		return "classify", r, err
	case strings.HasPrefix(q, "Which branch, pull request title and commit subject shapes"):
		none := map[string]string{"template": "", "file": "", "quote": ""}
		b, _ := json.Marshal(map[string]any{"branch": none, "pr_title": none, "commit": none, "reason": "epicflow fake: none stated"})
		return "conventions", string(b), nil
	}
	return "unknown", "epicflow fake: no canned architect turn for this", nil
}

// surfaces is the map of the repo the turn runs in, told by its remote.
func (t turn) surfaces() string {
	out, _ := gitOut(t.dir, "remote", "get-url", "origin")
	if strings.Contains(out, webRepo) {
		return surfaceMaps[webRepo]
	}
	return surfaceMaps[apiRepo]
}

func (t turn) classify() (string, error) {
	m := ticketQ.FindStringSubmatch(t.prompt)
	if m == nil {
		return "", errors.New("no ticket line in the classify question")
	}
	et, ok := ticketByTitle(m[2])
	if !ok {
		return "", fmt.Errorf("classify: no ticket titled %q", m[2])
	}
	choices := map[string]string{"size": "S"}
	for _, c := range choiceQ.FindAllStringSubmatch(t.prompt, -1) {
		name := strings.TrimPrefix(c[1], "surface:")
		switch {
		case slices.Contains(et.produces, name):
			choices[c[1]] = "produces"
		case slices.Contains(et.consumes, name):
			choices[c[1]] = "consumes"
		default:
			choices[c[1]] = "neither"
		}
	}
	r := map[string]any{"choices": choices, "reason": "epicflow fake: " + et.title}
	if strings.Contains(t.prompt, "builds_on lists") {
		r["builds_on"] = []string{}
	}
	b, err := json.Marshal(r)
	return string(b), err
}
