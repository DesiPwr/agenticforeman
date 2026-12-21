package cli

import (
	"context"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/setup"
)

// The operator-session rules tell a Claude session which afm
// commands to run, so every one they name must be a command afm has, with
// flags it reads.

const operatorRules = "../../docs/operator-session.md"

// rulePlaceholders are the values the rules' <placeholders> stand for when
// their commands are tried. A placeholder not here fails the test, so a new
// one is given a value that parses as the real one would.
var rulePlaceholders = map[string]string{
	"<mark>":    "0123456789abcdef",
	"<name>":    "main",
	"<ticket>":  "ABC-1",
	"<id>":      "4",
	"<option>":  "1",
	"<note>":    "the operator's reason",
	"<run>":     "3",
	"<agent>":   "builder-ABC-1",
	"<text>":    "the operator's reply",
	"<project>": "web",
}

var (
	inlineAFM   = regexp.MustCompile("`(afm [^`]+)`")
	placeholder = regexp.MustCompile(`<[^>]+>`)
)

// ruleCommands are the afm command lines in the rules: inline code and
// lines of fenced blocks that start with afm, placeholders filled in.
func ruleCommands(t *testing.T, doc string) [][]string {
	t.Helper()
	var lines []string
	for _, m := range inlineAFM.FindAllStringSubmatch(doc, -1) {
		lines = append(lines, m[1])
	}
	inBlock := false
	for l := range strings.SplitSeq(doc, "\n") {
		if strings.HasPrefix(l, "```") {
			inBlock = !inBlock
			continue
		}
		if inBlock && strings.HasPrefix(strings.TrimSpace(l), "afm ") {
			lines = append(lines, strings.TrimSpace(l))
		}
	}
	var cmds [][]string
	for _, l := range lines {
		filled := placeholder.ReplaceAllStringFunc(l, func(p string) string {
			v, ok := rulePlaceholders[p]
			if !ok {
				t.Errorf("rules command %q: no value for placeholder %s", l, p)
			}
			return v
		})
		cmds = append(cmds, shellWords(filled)[1:])
	}
	return cmds
}

func readRules(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(operatorRules)
	if err != nil {
		t.Fatalf("read the operator-session rules: %v", err)
	}
	return string(raw)
}

func TestOperatorRulesCommandsExist(t *testing.T) {
	cmds := ruleCommands(t, readRules(t))
	seen := map[string]bool{}
	for _, args := range cmds {
		seen[args[0]] = true
		a, _, stderr := apiApp(t, &apiBackend{ended: "finished"})
		a.Stdout = io.Discard
		a.ServersFn = func(context.Context) ([]ServerState, error) { return nil, nil }
		a.SetupFn = func(context.Context, SetupOptions) (setup.Report, error) { return setup.Report{}, nil }
		// afm inbox --wait waits for a change; the others answer at once.
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		code := a.Run(ctx, args)
		cancel()
		// A bare `afm merge` in the prose names the command: it must be
		// one afm has, its arguments given elsewhere.
		if len(args) == 1 && code == exitUsage {
			if strings.Contains(stderr.String(), "unknown command") {
				t.Errorf("the rules name afm %s, which afm does not have", args[0])
			}
			continue
		}
		// The fake server knows none of the rules' tickets or decisions,
		// so a call may fail; a command line afm cannot read may not.
		if code == exitUsage {
			t.Errorf("rules command afm %q does not parse: %s", args, stderr.String())
		}
	}
	// The commands the rules rest on: the servers, the wait, answering
	// and merging.
	for _, c := range []string{"servers", "inbox", "decide", "merge", "status", "timeline", "resume", "say"} {
		if !seen[c] {
			t.Errorf("the rules name no afm %s command", c)
		}
	}
}

// The parser of the rules' commands finds inline and fenced ones, and a
// misspelt flag fails, so the test above would catch one.
func TestRuleCommandsAreFoundAndChecked(t *testing.T) {
	doc := "Run `afm servers` first.\n\n```\nafm inbox --wait --since <mark>\n```\n"
	got := ruleCommands(t, doc)
	want := [][]string{{"servers"}, {"inbox", "--wait", "--since", "0123456789abcdef"}}
	if !slices.EqualFunc(got, want, slices.Equal) {
		t.Fatalf("ruleCommands = %q, want %q", got, want)
	}
	a, _, stderr := apiApp(t, &apiBackend{})
	if code := a.Run(context.Background(), []string{"inbox", "--wiat"}); code != exitUsage {
		t.Fatalf("a misspelt flag exits %d, want %d", code, exitUsage)
	}
	if code := a.Run(context.Background(), []string{"mege"}); code != exitUsage || !strings.Contains(stderr.String(), "unknown command") {
		t.Fatalf("a misspelt command exits %d, stderr %q; want unknown command", code, stderr.String())
	}
}

// The rules are for any operator: they name no organisation, team, repo or
// person, and the repo's CLAUDE.md points a session at them.
// The session takes automatic merging and reaching the operator when away
// from the switches the operator sets in Setup, which afm inbox prints
// after the feed; the rules quote those lines as afm prints them, on and
// off, so a session matches what it reads.
func TestOperatorRulesReadTheSwitchesAfmInboxPrints(t *testing.T) {
	doc := readRules(t)
	for _, sw := range sessionSwitches {
		for _, state := range []string{"on", "off"} {
			if line := sw.words + ": " + state; !strings.Contains(doc, "`"+line+"`") {
				t.Errorf("the operator-session rules do not quote `%s`, as afm inbox prints it", line)
			}
		}
	}
	if strings.Contains(doc, "written in their notes") {
		t.Error("the rules still take automatic merging from the operator's notes, not afm's switch")
	}
}

func TestOperatorRulesAreGenericAndFound(t *testing.T) {
	doc := strings.ToLower(readRules(t))
	for _, word := range []string{"linear", "naresh", "github.com/", "agenticforeman"} {
		if strings.Contains(doc, word) {
			t.Errorf("the operator-session rules name %q; keep organisation details in the operator's own pack or notes", word)
		}
	}
	raw, err := os.ReadFile("../../CLAUDE.md")
	if err != nil {
		t.Fatalf("read CLAUDE.md: %v", err)
	}
	if !strings.Contains(string(raw), "docs/operator-session.md") {
		t.Error("CLAUDE.md does not point at docs/operator-session.md")
	}
}
