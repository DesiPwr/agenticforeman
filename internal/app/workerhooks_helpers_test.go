package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
)

// argFile reads the file a turn's flag names.
func argFile(r runtime.Request, flag string) ([]byte, error) {
	i := slices.Index(r.Args, flag)
	if i < 0 || i+1 >= len(r.Args) {
		return nil, fmt.Errorf("the turn was given no %s: %v", flag, r.Args)
	}
	b, err := os.ReadFile(r.Args[i+1])
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", flag, err)
	}
	return b, nil
}

// mcpServerNames are the MCP servers the turn's config holds.
func mcpServerNames(r runtime.Request) ([]string, error) {
	b, err := argFile(r, "--mcp-config")
	if err != nil {
		return nil, err
	}
	var cfg struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		return nil, fmt.Errorf("decode the MCP config: %w", err)
	}
	return slices.Sorted(maps.Keys(cfg.MCPServers)), nil
}

// runHook runs the turn's hook for a Claude CLI event, such as
// PreToolUse, as the CLI would: the command its --settings file names, run
// here in-process as afm hook, with the turn's environment. It returns
// what the hook wrote.
func runHook(ctx context.Context, r runtime.Request, event string, input any) (string, error) {
	b, err := argFile(r, "--settings")
	if err != nil {
		return "", err
	}
	var s struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return "", fmt.Errorf("decode the turn's settings: %w", err)
	}
	if len(s.Hooks[event]) == 0 || len(s.Hooks[event][0].Hooks) == 0 {
		return "", fmt.Errorf("the turn's settings run no %s hook: %s", event, b)
	}
	words, err := shellWords(s.Hooks[event][0].Hooks[0].Command)
	if err != nil {
		return "", err
	}
	in, err := json.Marshal(input)
	if err != nil {
		return "", fmt.Errorf("encode the hook's input: %w", err)
	}
	env := map[string]string{}
	for _, kv := range r.Env {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	var out, errOut bytes.Buffer
	a := cli.App{HookFn: Hook, Stdin: bytes.NewReader(in), Stdout: &out, Stderr: &errOut, Getenv: func(k string) string { return env[k] }}
	if code := a.Run(ctx, words[1:]); code != 0 {
		return "", fmt.Errorf("afm hook exited %d: %s", code, errOut.String())
	}
	return out.String(), nil
}

// shellWords splits a command of single-quoted words, as shellQuote
// writes them.
func shellWords(cmd string) ([]string, error) {
	var words []string
	for rest := strings.TrimSpace(cmd); rest != ""; rest = strings.TrimSpace(rest) {
		if rest[0] != '\'' {
			return nil, fmt.Errorf("the hook command %q has an unquoted word", cmd)
		}
		var w strings.Builder
		i := 1
		for {
			j := strings.IndexByte(rest[i:], '\'')
			if j < 0 {
				return nil, fmt.Errorf("the hook command %q has an unclosed quote", cmd)
			}
			w.WriteString(rest[i : i+j])
			i += j + 1
			if !strings.HasPrefix(rest[i:], `\''`) {
				break
			}
			w.WriteString("'")
			i += 3
		}
		words = append(words, w.String())
		rest = rest[i:]
	}
	return words, nil
}
