//go:build integration

package hub

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/safeenv"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// TestLiveClaudeListsAndCallsTools starts the real claude CLI, on the
// operator's own login and the smallest model, with only afm's hub as its MCP
// server, as a builder. It checks the CLI connects, sees the builder's tools
// and not the architect's, and that a call lands in the store and the event
// log. It uses a little plan usage each run.
func TestLiveClaudeListsAndCallsTools(t *testing.T) {
	if _, err := exec.LookPath("claude"); err != nil {
		t.Skip("not run: claude is not on PATH")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	dir := t.TempDir()

	bin := filepath.Join(dir, "afm")
	if out, err := exec.CommandContext(ctx, "go", "build", "-o", bin, "../../cmd/afm").CombinedOutput(); err != nil {
		t.Fatalf("build afm: %v\n%s", err, out)
	}
	dbPath := filepath.Join(dir, "afm.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	run, err := st.CreateRun(ctx, store.Run{Epic: "DEV-11", StartedBy: "integration", State: "running"})
	if err != nil {
		t.Fatal(err)
	}

	token, err := st.IssueHubToken(ctx, store.HubToken{RunID: run.ID, Role: RoleBuilder, Agent: "builder-DEV-11", Ticket: "DEV-11"})
	if err != nil {
		t.Fatal(err)
	}
	// The same shape as app.HubMCPConfig, which this package cannot import.
	cfg := map[string]any{"mcpServers": map[string]any{"afm": map[string]any{
		"command": bin,
		"args":    []string{"hub", "--store", dbPath, "--run", strconv.FormatInt(run.ID, 10)},
		"env":     map[string]string{"AFM_HUB_TOKEN": token},
	}}}
	cfgPath := filepath.Join(dir, "mcp.json")
	raw, _ := json.Marshal(cfg)
	if err := os.WriteFile(cfgPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.CommandContext(ctx, "claude", "-p",
		"Call the mcp__afm__task_create tool once with title \"live check\". Then reply with the word ok.",
		"--model", "claude-haiku-4-5-20251001",
		"--output-format", "stream-json", "--verbose",
		"--mcp-config", cfgPath, "--strict-mcp-config",
		"--permission-mode", "dontAsk", "--allowedTools", "mcp__afm__task_create")
	cmd.Dir = dir
	cmd.Env = safeenv.Without(os.Environ())
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("claude: %v\nstderr: %s\nstdout: %s", err, stderr.String(), stdout.String())
	}

	tools := initTools(t, stdout.Bytes())
	if !slices.Contains(tools, "mcp__afm__task_create") || !slices.Contains(tools, "mcp__afm__contract_propose") {
		t.Errorf("claude's tools = %v, want the builder's hub tools", tools)
	}
	if slices.Contains(tools, "mcp__afm__contract_freeze") {
		t.Errorf("claude's tools = %v, want no contract_freeze for a builder", tools)
	}

	tasks, err := st.ListTasks(ctx, run.ID)
	if err != nil || len(tasks) != 1 || tasks[0].Title != "live check" || tasks[0].TicketKey != "DEV-11" {
		t.Errorf("tasks = %+v, %v; want the one claude created on DEV-11", tasks, err)
	}
	ev, err := st.ListEvents(ctx, run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	logged := slices.ContainsFunc(ev, func(e store.Event) bool { return e.Kind == EventToolCall && e.Subject == "task_create" })
	if !logged {
		t.Errorf("events = %+v, want the task_create call logged", ev)
	}
}

// initTools returns the tool names in the stream's init event.
func initTools(t *testing.T, stream []byte) []string {
	t.Helper()
	sc := bufio.NewScanner(bytes.NewReader(stream))
	sc.Buffer(nil, 8<<20)
	for sc.Scan() {
		var e struct {
			Type, Subtype string
			Tools         []string
			MCPServers    []struct{ Name, Status string } `json:"mcp_servers"`
		}
		if json.Unmarshal(sc.Bytes(), &e) != nil || e.Type != "system" || e.Subtype != "init" {
			continue
		}
		t.Logf("mcp servers: %+v", e.MCPServers)
		return e.Tools
	}
	t.Fatalf("no init event in the stream:\n%s", stream)
	return nil
}
