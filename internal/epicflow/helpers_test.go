//go:build epic

package epicflow

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func contains(s, sub string) bool { return strings.Contains(s, sub) }

// readTicket is a ticket's file in the pack's file tracker.
func readTicket(t *testing.T, w *world, key string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(w.pack, "tickets", key+".md"))
	if err != nil {
		t.Fatalf("read ticket %s: %v", key, err)
	}
	return string(b)
}

// frontMatter is a ticket's front matter field, "" when it has none.
func frontMatter(body, field string) string {
	lines := strings.Split(body, "\n")
	for i, line := range lines {
		if i > 0 && line == "---" {
			break
		}
		if v, ok := strings.CutPrefix(line, field+":"); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// claudeCalls are the fake claude's calls so far.
func claudeCalls(w *world) []claudeCall {
	f, err := os.Open(filepath.Join(w.claudeDir, "calls.jsonl"))
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []claudeCall
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		var c claudeCall
		if json.Unmarshal(sc.Bytes(), &c) == nil {
			out = append(out, c)
		}
	}
	return out
}

// reportUnknownTurns fails the test for every turn the fake claude had no
// answer for, or failed: afm asked an agent something this flow does not
// expect.
func (f *flow) reportUnknownTurns() {
	for _, c := range claudeCalls(f.w) {
		if c.Kind == "unknown" || c.Err != "" {
			f.t.Errorf("claude turn %s in %s failed or was not expected: %s\nargs %q\nprompt:\n%s", c.Kind, c.Dir, c.Err, c.Args, c.Prompt)
		}
	}
}

// describe is where the flow stands, for a failure: the epic, the runs,
// the open decisions and inbox, the tickets and the agents' turns.
func (f *flow) describe() string {
	var b strings.Builder
	get := func(path string) {
		var v any
		if err := f.w.call(context.Background(), http.MethodGet, path, nil, &v); err != nil {
			fmt.Fprintf(&b, "%s: %v\n", path, err)
			return
		}
		out, _ := json.MarshalIndent(v, "", "  ")
		fmt.Fprintf(&b, "%s:\n%s\n", path, head(string(out), 6000))
	}
	get("/epics/" + epicKey)
	get("/runs")
	get("/decisions/open")
	get("/inbox")
	if f.run != 0 {
		get("/runs/" + itoa(f.run))
		get("/runs/" + itoa(f.run) + "/plan")
	}
	kinds := map[string]int{}
	shown := map[string]bool{}
	for _, c := range claudeCalls(f.w) {
		kinds[c.Kind]++
		if c.Err != "" || c.Kind == "unknown" || !shown[c.Kind] {
			shown[c.Kind] = true
			fmt.Fprintf(&b, "claude %s in %s: err %q\n  prompt: %s\n  reply: %s\n", c.Kind, c.Dir, c.Err, c.Prompt, c.Reply)
		}
	}
	fmt.Fprintf(&b, "claude turns: %v\n", kinds)
	entries, _ := os.ReadDir(filepath.Join(f.w.pack, "tickets"))
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".md") && !strings.HasSuffix(e.Name(), ".comments.md") {
			body, _ := os.ReadFile(filepath.Join(f.w.pack, "tickets", e.Name()))
			fmt.Fprintf(&b, "%s: status %s, blocked by %q\n", e.Name(), frontMatter(string(body), "status"),
				frontMatter(string(body), "blocked_by"))
		}
	}
	return b.String()
}
