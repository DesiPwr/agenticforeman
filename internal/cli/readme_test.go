package cli

import (
	"context"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/setup"
)

// The guide's install section and the README's quick start are what a
// first-time operator copies, so every afm command in them must parse with
// the flags afm really has.

func readUsage(t *testing.T) string {
	t.Helper()
	return readSection(t, "../../docs/guide.md", "Install and run")
}

func readQuickStart(t *testing.T) string {
	t.Helper()
	return readSection(t, "../../README.md", "Quick start")
}

// readSection returns the ## heading section of the Markdown file at path.
func readSection(t *testing.T, path, heading string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	_, usage, ok := strings.Cut(string(raw), "\n## "+heading+"\n")
	if !ok {
		t.Fatalf("%s has no ## %s section", path, heading)
	}
	if next := strings.Index(usage, "\n## "); next >= 0 {
		usage = usage[:next]
	}
	return usage
}

// readmeCommands returns the afm commands in the fenced code blocks of usage,
// joining lines continued with a backslash. `go run ./cmd/afm` counts as afm.
func readmeCommands(usage string) [][]string {
	var cmds [][]string
	inBlock, line := false, ""
	for _, l := range strings.Split(usage, "\n") {
		if strings.HasPrefix(l, "```") {
			inBlock = !inBlock
			continue
		}
		if !inBlock {
			continue
		}
		l = strings.TrimSpace(l)
		if cont, ok := strings.CutSuffix(l, `\`); ok {
			line += cont + " "
			continue
		}
		line += l
		words := shellWords(line)
		line = ""
		switch {
		case len(words) > 1 && words[0] == "afm":
			cmds = append(cmds, words[1:])
		case len(words) > 3 && words[0] == "go" && words[1] == "run" && words[2] == "./cmd/afm":
			cmds = append(cmds, words[3:])
		}
	}
	return cmds
}

// shellWords splits s on spaces, keeping double-quoted text as one word.
func shellWords(s string) []string {
	var words []string
	var cur strings.Builder
	quoted, inWord := false, false
	for _, r := range s {
		switch {
		case r == '"':
			quoted, inWord = !quoted, true
		case r == ' ' && !quoted:
			if inWord {
				words = append(words, cur.String())
				cur.Reset()
			}
			inWord = false
		default:
			cur.WriteRune(r)
			inWord = true
		}
	}
	if inWord {
		words = append(words, cur.String())
	}
	return words
}

func TestShellWords(t *testing.T) {
	tests := []struct {
		in   string
		want []string
	}{
		{in: `afm run --project "AgenticForeman 0.1"  --team DEV`, want: []string{"afm", "run", "--project", "AgenticForeman 0.1", "--team", "DEV"}},
		{in: "", want: nil},
		{in: "   afm   status  ", want: []string{"afm", "status"}},
		{in: `afm "unclosed quote`, want: []string{"afm", "unclosed quote"}},
		{in: `afm ""`, want: []string{"afm", ""}},
	}
	for _, tt := range tests {
		if got := shellWords(tt.in); !slices.Equal(got, tt.want) {
			t.Errorf("shellWords(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestReadmeUsageCommandsParse(t *testing.T) {
	cmds := append(readmeCommands(readUsage(t)), readmeCommands(readQuickStart(t))...)
	seen := map[string]bool{}
	for _, args := range cmds {
		seen[args[0]] = true
		a, _, stderr := apiApp(t, &apiBackend{ended: "finished"})
		a.Stdout = io.Discard
		a.SelfUpdateFn = func(context.Context, SelfUpdateOptions, io.Writer) error { return nil }
		a.ServeFn = func(context.Context, ServeOptions) error { return nil }
		a.ServersFn = func(context.Context) ([]ServerState, error) { return nil, nil }
		a.SetupFn = func(context.Context, SetupOptions) (setup.Report, error) { return setup.Report{}, nil }
		a.OpenURL = func(context.Context, string) error { return nil }
		// afm watch follows its stream until the context ends; the others
		// answer at once.
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		code := a.Run(ctx, args)
		cancel()
		if code != exitOK {
			t.Errorf("README command afm %q: exit %d, stderr %q", args, code, stderr.String())
		}
	}
	for _, c := range []string{"self-update", "plan", "run", "serve", "start", "status", "watch", "merge", "gc"} {
		if !seen[c] {
			t.Errorf("README Usage shows no afm %s command", c)
		}
	}
}

func TestReadmeUsageSaysWhatAFirstRunNeeds(t *testing.T) {
	usage := readUsage(t)
	for _, want := range []string{"--project", "--team", "--github-repo", "--builders", "LINEAR_API_KEY", "`gh`", "`claude`"} {
		if !strings.Contains(usage, want) {
			t.Errorf("README Usage does not mention %s", want)
		}
	}
}

func TestReadmeStatusIsCurrent(t *testing.T) {
	raw, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatalf("read README: %v", err)
	}
	if strings.Contains(string(raw), "kernel next") {
		t.Error("README status still says the kernel is next")
	}
}
