package claudecli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// The test binary doubles as a fake claude CLI. When FAKE_CLAUDE is set it
// runs fakeClaude instead of the tests. The scenario comes from the prompt on
// stdin ("<scenario> <tag>"), so one runner can drive several scenarios, and
// the fake records what it was given to $FAKE_RECORD/<tag>.json.

const fakeMode = "FAKE_CLAUDE"

type fakeRecord struct {
	Args  []string `json:"args"`
	Dir   string   `json:"dir"`
	Env   []string `json:"env"`
	Stdin string   `json:"stdin"`
	// The files --mcp-config and --settings named, read during the turn,
	// since afm removes them once it ends.
	MCPConfig string `json:"mcp_config"`
	Settings  string `json:"settings"`
}

// flagFile returns the contents of the file named by flag in args, or "".
func flagFile(args []string, flag string) string {
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			b, _ := os.ReadFile(args[i+1])
			return string(b)
		}
	}
	return ""
}

func fakeClaude(mode string) int {
	if mode == "sleep" {
		// Stands in for a process that never ends; the test kills it, so
		// nothing waits on the minute running out.
		time.Sleep(time.Minute)
		return 0
	}
	if len(os.Args) == 3 && os.Args[1] == "-p" && os.Args[2] == "/usage" {
		return fakeUsage(os.Getenv("FAKE_USAGE"))
	}
	if len(os.Args) == 4 && os.Args[1] == "mcp" && os.Args[2] == "get" {
		return fakeMCPGet(os.Args[3], os.Getenv("FAKE_MCP"))
	}
	stdin, _ := io.ReadAll(os.Stdin)
	scenario, tag, _ := strings.Cut(strings.TrimSpace(string(stdin)), " ")
	dir, _ := os.Getwd()
	rec := fakeRecord{Args: os.Args[1:], Dir: dir, Env: os.Environ(), Stdin: string(stdin),
		MCPConfig: flagFile(os.Args, "--mcp-config"), Settings: flagFile(os.Args, "--settings")}
	if b, err := json.Marshal(rec); err == nil {
		_ = os.WriteFile(filepath.Join(os.Getenv("FAKE_RECORD"), tag+".json"), b, 0o600)
	}

	session := "sess-new"
	for i, a := range os.Args {
		if a == "--resume" && i+1 < len(os.Args) {
			session = os.Args[i+1]
		}
	}
	emit := func(format string, args ...any) { fmt.Printf(format+"\n", args...) }
	initLine := `{"type":"system","subtype":"init","session_id":"` + session + `"}`
	// usageAt reports seven-day utilization u resetting at the given Unix time.
	usageAt := func(status string, u float64, resetsAt int64) {
		emit(`{"type":"rate_limit_event","rate_limit_info":{"status":%q,"unifiedWindows":`+
			`{"seven_day":{"utilization":%g,"resetsAt":%d},"five_hour":{"utilization":0.05,"resetsAt":%d}}},`+
			`"session_id":%q}`, status, u, resetsAt, resetsAt, session)
	}
	const future = 4102444800 // 2100-01-01
	usage := func(status string, u float64) { usageAt(status, u, future) }
	result := func(isError bool, text string) {
		t, _ := json.Marshal(text)
		emit(`{"type":"result","subtype":"success","is_error":%t,"result":%s,"session_id":%q,"total_cost_usd":0.0125,`+
			`"usage":{"input_tokens":3,"cache_creation_input_tokens":200,"cache_read_input_tokens":4000,"output_tokens":50}}`,
			isError, t, session)
	}
	const report = "Done.\n\n```afm-report\n{\"status\":\"done\",\"summary\":\"built it\"}\n```"

	switch scenario {
	case "ok":
		emit(initLine)
		emit("this line is not JSON and must be skipped")
		usage("allowed", 0.37)
		emit(`{"type":"assistant","message":{"content":[{"type":"text","text":"working"}]},"session_id":%q}`, session)
		result(false, report)
	case "tools":
		// Text and a tool call in one assistant message, then the tool's
		// result as a user message. This follows the stream-json shape the
		// Agent SDK documents; it was not captured from a live run, so the
		// integration test checks the real CLI reports a tool call too.
		emit(initLine)
		emit(`{"type":"assistant","message":{"content":[{"type":"text","text":"Editing."},`+
			`{"type":"tool_use","id":"toolu_1","name":"Edit","input":{"file_path":"api/x.go"}}]},"session_id":%q}`, session)
		emit(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"ok"}]},"session_id":%q}`, session)
		result(false, report)
	case "checkwait", "checkthenhang":
		// A run_check call whose result comes back after two seconds, longer
		// than the test's turn cap; then the turn ends, or hangs until killed.
		emit(initLine)
		emit(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"toolu_c1","name":"mcp__afm__run_check",`+
			`"input":{"check":"make test"}}]},"session_id":%q}`, session)
		time.Sleep(2 * time.Second)
		emit(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_c1","content":"passed"}]},"session_id":%q}`, session)
		if scenario == "checkthenhang" {
			time.Sleep(time.Minute)
		}
		result(false, report)
	case "hook":
		// Runs the PreToolUse hook of the --settings file once, through the
		// shell with the turn's environment, as the CLI runs a hook.
		emit(initLine)
		runPreToolUseHook(flagFile(os.Args, "--settings"))
		result(false, report)
	case "noreport":
		emit(initLine)
		result(false, "Finished, but forgot the report.")
	case "usage90":
		emit(initLine)
		usage("allowed_warning", 0.9)
		result(false, report)
	case "fivehour":
		// The five-hour window is fuller than the seven-day one.
		emit(initLine)
		emit(`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","unifiedWindows":`+
			`{"seven_day":{"utilization":0.2,"resetsAt":%d},"five_hour":{"utilization":0.6,"resetsAt":%d}}},`+
			`"session_id":%q}`, future, future, session)
		result(false, report)
	case "sevenonly":
		// The line Claude Code 2.1.284 wrote on an individual plan
		// with a reset that
		// stays in the future.
		emit(initLine)
		emit(`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","resetsAt":%d,"rateLimitType":"seven_day",`+
			`"overageStatus":"rejected","overageDisabledReason":"org_level_disabled","isUsingOverage":false,`+
			`"unifiedWindows":{"seven_day":{"utilization":0.69,"resetsAt":%d}}},"session_id":%q}`, future, future, session)
		result(false, report)
	case "usage90past":
		// High usage in a window that has already reset.
		emit(initLine)
		usageAt("allowed_warning", 0.9, 1)
		result(false, report)
	case "rejected":
		emit(initLine)
		usage("rejected", 1)
		result(true, "You've hit your limit")
		return 1
	case "auth":
		// Shape captured from Claude Code 2.1.284 with no login.
		emit(initLine)
		emit(`{"type":"assistant","message":{"content":[{"type":"text","text":"Not logged in · Please run /login"}]},`+
			`"error":"authentication_failed","is_api_error_message":true,"session_id":%q}`, session)
		result(true, "Not logged in · Please run /login")
		return 1
	case "errorresult":
		emit(initLine)
		result(true, "something failed")
		return 1
	case "crash":
		fmt.Fprintln(os.Stderr, "boom: the CLI fell over")
		return 3
	case "hang":
		emit(initLine)
		child := exec.CommandContext(context.Background(), os.Args[0])
		child.Env = append(os.Environ(), fakeMode+"=sleep")
		if err := child.Start(); err == nil {
			pid := strconv.Itoa(child.Process.Pid)
			_ = os.WriteFile(filepath.Join(os.Getenv("FAKE_RECORD"), tag+".child"), []byte(pid), 0o600)
		}
		// Hangs until the test kills it; nothing waits on the minute
		// running out.
		time.Sleep(time.Minute)
	default:
		fmt.Fprintf(os.Stderr, "fake claude: unknown scenario %q\n", scenario)
		return 2
	}
	return 0
}

// runPreToolUseHook runs the first PreToolUse hook command of settings with
// sh -c and a Bash call's input on stdin, ignoring how it ends, as the CLI
// goes on after a hook that fails.
func runPreToolUseHook(settings string) {
	var s struct {
		Hooks map[string][]struct {
			Hooks []struct{ Command string } `json:"hooks"`
		} `json:"hooks"`
	}
	if json.Unmarshal([]byte(settings), &s) != nil || len(s.Hooks["PreToolUse"]) == 0 || len(s.Hooks["PreToolUse"][0].Hooks) == 0 {
		return
	}
	cmd := exec.CommandContext(context.Background(), "/bin/sh", "-c", s.Hooks["PreToolUse"][0].Hooks[0].Command)
	cmd.Stdin = strings.NewReader(`{"tool_name":"Bash","tool_input":{"command":"git status"}}`)
	_ = cmd.Run()
}

// capturedUsage is the line Claude Code 2.1.284 printed for `claude -p
// "/usage"`. The lines around it
// stand in for the session breakdown, which was left out of the repo.
const capturedUsage = "Plan usage\n\nCurrent week (all models): 69% used · resets Nov 29 at 8am (America/New_York)\n\n" +
	"Local sessions by skill, plugin and MCP server\n  (left out)\n"

// fakeUsage answers `claude -p "/usage"` as the scenario in $FAKE_USAGE
// says, and records its arguments and environment to $FAKE_RECORD/usage.json.
func fakeUsage(scenario string) int {
	rec := fakeRecord{Args: os.Args[1:], Env: os.Environ()}
	if b, err := json.Marshal(rec); err == nil {
		_ = os.WriteFile(filepath.Join(os.Getenv("FAKE_RECORD"), "usage.json"), b, 0o600)
	}
	switch scenario {
	case "captured":
		fmt.Print(capturedUsage)
	case "garbage":
		// A format afm does not know, such as a future CLI might print.
		fmt.Print("Weekly limit: about two thirds gone\n")
	case "crash":
		fmt.Fprintln(os.Stderr, "boom: /usage fell over")
		return 3
	default:
		fmt.Fprintf(os.Stderr, "fake claude: unknown usage scenario %q\n", scenario)
		return 2
	}
	return 0
}
