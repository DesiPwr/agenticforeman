//go:build integration

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// unreachable is the fake gh and claude first on the server's PATH: afm
// serve reaches neither GitHub nor Claude from a test.
const unreachable = "#!/bin/sh\necho \"$0 is not reachable from afm's integration test\" >&2\nexit 1\n"

// The afm binary, built from this checkout, runs the operator's daily
// read commands against afm serve on a throwaway store and port, as an
// operator's terminal does: each exits 0 with its heading.
func TestTheBuiltBinaryAnswersAgainstAfmServe(t *testing.T) {
	dir := t.TempDir()
	afm := buildAfm(t, dir)
	home := filepath.Join(dir, "home")
	afmDir := filepath.Join(home, ".afm")
	if err := os.MkdirAll(afmDir, 0o700); err != nil {
		t.Fatal(err)
	}
	storePath, tokenFile := filepath.Join(afmDir, "itest.db"), filepath.Join(afmDir, "itest.token")
	seedStore(t, storePath)
	addr := freeAddr(t)
	servers := fmt.Sprintf("[servers.itest]\naddr = %q\ntoken_file = %q\n", addr, tokenFile)
	if err := os.WriteFile(filepath.Join(afmDir, "servers.toml"), []byte(servers), 0o600); err != nil {
		t.Fatal(err)
	}
	env := serverEnv(t, dir, home)

	ctx, cancel := context.WithCancel(context.Background())
	serve := exec.CommandContext(ctx, afm, "serve", "--addr", addr, "--store", storePath, "--token-file", tokenFile,
		"--pack", writePack(t, dir))
	serve.Env = env
	var serveLog bytes.Buffer
	serve.Stdout, serve.Stderr = &serveLog, &serveLog
	if err := serve.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		_ = serve.Wait()
		if t.Failed() {
			t.Logf("afm serve said:\n%s", serveLog.String())
		}
	})
	waitListening(t, addr)

	for _, tt := range []struct {
		args []string
		want []string
	}{
		{[]string{"servers"}, []string{"NAME", "STATE", "itest", "up"}},
		{[]string{"project", "list"}, []string{"widgets", "acme/widgets"}},
		{[]string{"inbox"}, []string{"which db?", "Switches"}},
		{[]string{"status"}, []string{"Widgets", "DEV-1"}},
	} {
		cmd := exec.CommandContext(ctx, afm, tt.args...)
		cmd.Env = append(env, "AFM_SERVER=itest")
		var out, errOut bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errOut
		err := cmd.Run()
		for _, w := range tt.want {
			if err != nil || !strings.Contains(out.String(), w) {
				t.Errorf("afm %s = %v, stdout %q, stderr %q; want exit 0 saying %q", strings.Join(tt.args, " "), err, out.String(), errOut.String(), w)
				break
			}
		}
	}
}

// buildAfm builds this checkout's afm into dir.
func buildAfm(t *testing.T, dir string) string {
	t.Helper()
	bin := filepath.Join(dir, "afm")
	build := exec.CommandContext(context.Background(), "go", "build", "-o", bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

// seedStore gives the store a running run of Widgets with a ticket, a
// kept project and a builder's question to the operator.
func seedStore(t *testing.T, path string) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	r, err := st.CreateRun(ctx, store.Run{Epic: "Widgets", StartedBy: "itest", State: store.RunStopped, Repo: "acme/widgets"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: "DEV-1", State: "building", Branch: "afm/dev-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SendMessage(ctx, store.Message{RunID: r.ID, From: "builder-DEV-1", To: "operator", Kind: store.KindQuestion, Body: "which db?"}); err != nil {
		t.Fatal(err)
	}
	opts, err := json.Marshal(map[string]any{"GitHubRepo": "acme/widgets", "Repo": t.TempDir(), "Base": "main", "Checks": []string{"make test"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateProject(ctx, store.Project{Name: "widgets", Options: string(opts)}); err != nil {
		t.Fatal(err)
	}
}

// writePack writes a pack whose tracker is a folder of files, so the
// server reaches no tracker.
func writePack(t *testing.T, dir string) string {
	t.Helper()
	p := filepath.Join(dir, "pack")
	if err := os.MkdirAll(filepath.Join(p, "tickets"), 0o700); err != nil {
		t.Fatal(err)
	}
	toml := "[tracker]\nkind = \"file\"\ndir = \"tickets\"\nprefix = \"DEV\"\nteam = \"DEV\"\n\n" +
		"[[setup]]\nname = \"Tickets\"\ninstructions = \"The test writes its tickets into tickets/.\"\n"
	if err := os.WriteFile(filepath.Join(p, "pack.toml"), []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// serverEnv is the environment afm runs in: home its own, the fake gh and
// claude first on PATH, and no keys to the operator's services.
func serverEnv(t *testing.T, dir, home string) []string {
	t.Helper()
	bin := filepath.Join(dir, "fakes")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"gh", "claude"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(unreachable), 0o700); err != nil { //nolint:gosec // G306: the test's own fake
			t.Fatal(err)
		}
	}
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		switch {
		case name == "HOME", name == "PATH", strings.HasPrefix(name, "AFM_"), name == "CLAUDE_CONFIG_DIR",
			name == "LINEAR_API_KEY", name == "GH_TOKEN", name == "GITHUB_TOKEN":
			continue
		}
		env = append(env, kv)
	}
	return append(env, "HOME="+home, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// freeAddr is a loopback address with a port nothing listens on.
func freeAddr(t *testing.T) string {
	t.Helper()
	var lc net.ListenConfig
	l, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

// waitListening waits until afm serve accepts connections on addr.
func waitListening(t *testing.T, addr string) {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	d := net.Dialer{Timeout: time.Second}
	for {
		c, err := d.DialContext(context.Background(), "tcp", addr)
		if err == nil {
			_ = c.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("afm serve never listened on %s: %v", addr, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
