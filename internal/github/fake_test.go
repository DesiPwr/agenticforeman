package github

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// The test binary doubles as a fake gh when FAKE_GH_DIR is set. It appends
// every call to $FAKE_GH_DIR/calls.jsonl and answers from files a test puts
// in that directory: list.json for `pr list`, view-<n>.json for `pr view <n>`,
// and create-fail or edit-fail for a failing `pr create` or `pr edit`. A
// no-drafts file makes a draft `pr create` and `pr ready --undo` fail as a
// repo without drafts does. A file named hang makes every call sleep for a
// minute first. Like gh 2.106 it refuses a response holding terminal escape
// sequences unless given --allow-escape-sequences; an old-gh file makes it a
// gh from before that flag (see fakeEscapes).

const fakeDirEnv = "FAKE_GH_DIR"

// fakeEnv is the environment that makes the test binary answer as gh from
// dir. A race-enabled binary sleeps a second before it exits, unless GORACE
// says not to, and every gh call is one such binary.
func fakeEnv(dir string) []string {
	return append(os.Environ(), fakeDirEnv+"="+dir, "GORACE=atexit_sleep_ms=0")
}

type ghCall struct {
	Args  []string `json:"args"`
	Stdin string   `json:"stdin"`
}

func record(dir string, args []string) {
	stdin := ""
	if len(args) >= 2 && args[0] == "pr" && slices.Contains(args, "--body-file") {
		b, _ := io.ReadAll(os.Stdin)
		stdin = string(b)
	}
	if b, err := json.Marshal(ghCall{Args: args, Stdin: stdin}); err == nil {
		f, err := os.OpenFile(filepath.Join(dir, "calls.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = f.Write(append(b, '\n'))
			_ = f.Close()
		}
	}
}

func fakeGH(dir string) int {
	args := os.Args[1:]
	record(dir, args)
	if _, err := os.Stat(filepath.Join(dir, "hang")); err == nil {
		// Hangs until the test's timeout kills it; nothing waits on the
		// minute running out.
		time.Sleep(time.Minute)
	}
	if len(args) >= 1 && args[0] == "api" {
		return fakeAPI(dir, args[1:])
	}
	if len(args) < 2 || args[0] != "pr" {
		fmt.Fprintln(os.Stderr, "fake gh: unsupported", args)
		return 2
	}
	switch args[1] {
	case "list":
		return printFile(filepath.Join(dir, "list.json"), "[]")
	case "create", "ready":
		return fakeCreate(dir, args)
	case "edit":
		if _, err := os.Stat(filepath.Join(dir, "edit-fail")); err == nil {
			fmt.Fprintln(os.Stderr, "GraphQL: something went wrong")
			return 1
		}
		return 0
	case "view":
		if len(args) < 3 {
			return 2
		}
		path := filepath.Join(dir, "view-"+args[2]+".json")
		if _, err := os.Stat(path); err != nil {
			fmt.Fprintf(os.Stderr, "GraphQL: Could not resolve to a PullRequest with the number of %s. (repository.pullRequest)\n", args[2])
			return 1
		}
		return printFile(path, "")
	}
	fmt.Fprintln(os.Stderr, "fake gh: unsupported", strings.Join(args, " "))
	return 2
}

// fakeCreate answers `pr create` and `pr ready`.
func fakeCreate(dir string, args []string) int {
	if _, err := os.Stat(filepath.Join(dir, "no-drafts")); err == nil && (slices.Contains(args, "--draft") || slices.Contains(args, "--undo")) {
		fmt.Fprintln(os.Stderr, "GraphQL: Draft pull requests are not supported in this repository. (createPullRequest)")
		return 1
	}
	if args[1] == "ready" {
		return 0
	}
	if _, err := os.Stat(filepath.Join(dir, "create-fail")); err == nil {
		fmt.Fprintln(os.Stderr, "GraphQL: something went wrong (createPullRequest)")
		return 1
	}
	fmt.Println("https://github.com/o/r/pull/42")
	return 0
}

// fakeAPI answers `gh api -i` from api-<METHOD>-<path>.http, the path's
// slashes and query marks turned into underscores, holding a whole response
// as gh prints it with -i: status line, headers, a blank line, the body. A
// request whose If-None-Match matches the file's ETag is answered 304. Like
// gh, any status over 299 exits 1 after printing.
func fakeAPI(dir string, args []string) int {
	method, inm, path := "GET", "", ""
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "-X" && i+1 < len(args):
			method = args[i+1]
			i++
		case a == "-H" && i+1 < len(args):
			if v, ok := strings.CutPrefix(args[i+1], "If-None-Match: "); ok {
				inm = v
			}
			i++
		case (a == "-f" || a == "-F") && i+1 < len(args):
			i++
		case strings.HasPrefix(a, "-"):
		default:
			path = a
		}
	}
	name := "api-" + method + "-" + strings.NewReplacer("/", "_", "?", "_", "&", "_", "=", "_").Replace(path) + ".http"
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		fmt.Println("HTTP/2.0 404 Not Found")
		fmt.Println()
		fmt.Println(`{"message":"Not Found"}`)
		fmt.Fprintln(os.Stderr, "gh: Not Found (HTTP 404)")
		return 1
	}
	resp := string(b)
	if code, refused := fakeEscapes(dir, args, resp); refused {
		return code
	}
	if etag := headerIn(resp, "Etag"); inm != "" && etag == inm {
		fmt.Printf("HTTP/2.0 304 Not Modified\nEtag: %s\n\n", etag)
		fmt.Fprintln(os.Stderr, "gh: HTTP 304")
		return 1
	}
	fmt.Print(resp)
	if strings.HasPrefix(resp, "HTTP/2.0 2") {
		return 0
	}
	fmt.Fprintln(os.Stderr, "gh: HTTP error")
	return 1
}

// fakeEscapes answers as gh 2.106 does a response holding terminal escape
// sequences: refused, printing nothing, unless --allow-escape-sequences is
// given. With an old-gh file in dir it answers as a gh from before that
// flag, which knows no such flag and prints any response.
func fakeEscapes(dir string, args []string, resp string) (int, bool) {
	allow := slices.Contains(args, "--allow-escape-sequences")
	if _, err := os.Stat(filepath.Join(dir, "old-gh")); err == nil {
		if allow {
			fmt.Fprintln(os.Stderr, "unknown flag: --allow-escape-sequences\n\nUsage:  gh api <endpoint> [flags]")
			return 1, true
		}
		return 0, false
	}
	if !allow && strings.Contains(resp, "\x1b") {
		fmt.Fprintln(os.Stderr, "the response contains terminal escape sequences; pass --allow-escape-sequences to output it anyway")
		return 1, true
	}
	return 0, false
}

func headerIn(resp, name string) string {
	for _, l := range strings.Split(resp, "\n") {
		if l == "" {
			break
		}
		if k, v, ok := strings.Cut(l, ": "); ok && strings.EqualFold(k, name) {
			return v
		}
	}
	return ""
}

func printFile(path, fallback string) int {
	b, err := os.ReadFile(path)
	if err != nil {
		fmt.Println(fallback)
		return 0
	}
	fmt.Print(string(b))
	return 0
}
