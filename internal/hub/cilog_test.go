package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// keepLogs keeps logs as key's last CI fix round's, as the scheduler does.
func keepLogs(t *testing.T, f fixture, key string, pr int, logs ...store.CILog) {
	t.Helper()
	if err := f.st.SetCILogs(context.Background(), f.run.ID, key, pr, "h1", logs); err != nil {
		t.Fatal(err)
	}
}

func numbered(n int) string {
	lines := make([]string, n)
	for i := range lines {
		lines[i] = fmt.Sprintf("log line %d", i+1)
	}
	lines[499] = "--- FAIL: TestLogin (0.01s)"
	return strings.Join(lines, "\n")
}

// a builder reads more of a failed check's log on its own pull
// request through afm, by line range or by a search, with no gh access.
func TestABuilderReadsMoreOfAFailedChecksLog(t *testing.T) {
	f := newFixture(t)
	keepLogs(t, f, "DEV-1", 5, store.CILog{Check: "e2e", JobID: 7, Log: numbered(2000)})
	b := f.server(t, RoleBuilder, BuilderName("DEV-1"), "DEV-1")

	var got ciLogOut
	decode(t, call(t, b, "ci_log", `{"check":"e2e","from":120,"to":122}`), &got)
	if got.Text != "120: log line 120\n121: log line 121\n122: log line 122" || got.Lines != 2000 || got.PR != 5 {
		t.Errorf("a range = %+v", got)
	}
	decode(t, call(t, b, "ci_log", `{"check":"e2e","search":"--- FAIL"}`), &got)
	if !strings.Contains(got.Text, "500: --- FAIL: TestLogin") || !strings.Contains(got.Text, "498: log line 498") || strings.Contains(got.Text, "490:") {
		t.Errorf("a search = %+v, want the matching line with a few around it", got)
	}
	decode(t, call(t, b, "ci_log", `{"check":"e2e"}`), &got)
	if !strings.HasSuffix(got.Text, "2000: log line 2000") || strings.Contains(got.Text, "1000:") {
		t.Errorf("no range = %+v, want the log's end", got)
	}
	decode(t, call(t, b, "ci_log", `{"check":"e2e","from":1,"to":2000}`), &got)
	if strings.Count(got.Text, "\n")+1 > ciLogLines || !strings.Contains(got.Note, "ask again from") {
		t.Errorf("a range past the limit = %d lines, note %q", strings.Count(got.Text, "\n")+1, got.Note)
	}
	callFails(t, b, "ci_log", `{"check":"e2e","search":"no such text"}`, "no line")
}

// The tool reads only checks on the builder's own pull request: another
// ticket's check is refused, and says which checks it may read.
func TestCILogRefusesAnotherTicketsCheck(t *testing.T) {
	f := newFixture(t)
	keepLogs(t, f, "DEV-1", 5, store.CILog{Check: "e2e", JobID: 7, Log: "mine"})
	keepLogs(t, f, "DEV-2", 6, store.CILog{Check: "test", JobID: 8, Log: "theirs"})
	b := f.server(t, RoleBuilder, BuilderName("DEV-1"), "DEV-1")
	callFails(t, b, "ci_log", `{"check":"test"}`, "e2e")
	callFails(t, b, "ci_log", `{"check":"test"}`, "your pull request")
	callFails(t, f.server(t, RoleBuilder, "builder-x", ""), "ci_log", `{"check":"e2e"}`, "not working on a ticket")
	callFails(t, f.server(t, RoleQA, "qa-1", "DEV-1"), "ci_log", `{"check":"e2e"}`, "may not call")
}

func decode(t *testing.T, text string, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(text), v); err != nil {
		t.Fatalf("decode %s: %v", text, err)
	}
}
