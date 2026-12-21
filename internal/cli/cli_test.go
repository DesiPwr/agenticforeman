package cli

import (
	"bytes"
	"context"
	"runtime/debug"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{name: "version", args: []string{"version"}, wantCode: 0, wantStdout: "afm v1.2.3\nweb UI: not built in\n"},
		{name: "help", args: []string{"help"}, wantCode: 0, wantStdout: "Usage: afm <command>"},
		{name: "short help flag", args: []string{"-h"}, wantCode: 0, wantStdout: "Usage: afm <command>"},
		{name: "long help flag", args: []string{"--help"}, wantCode: 0, wantStdout: "Usage: afm <command>"},
		{name: "no command", args: nil, wantCode: 2, wantStderr: "Usage: afm <command>"},
		{name: "unknown command", args: []string{"bogus"}, wantCode: 2, wantStderr: `afm: unknown command "bogus"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			app := App{Version: "v1.2.3", Stdout: &stdout, Stderr: &stderr}

			code := app.Run(context.Background(), tt.args)

			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
			assertOutput(t, "stdout", stdout.String(), tt.wantStdout)
			assertOutput(t, "stderr", stderr.String(), tt.wantStderr)
		})
	}
}

func TestVersionSaysTheUIIsBuiltIn(t *testing.T) {
	var stdout bytes.Buffer
	app := App{Version: "v1.2.3", UI: true, Stdout: &stdout, Stderr: &bytes.Buffer{}}
	if code := app.Run(context.Background(), []string{"version"}); code != 0 || stdout.String() != "afm v1.2.3\nweb UI: built in\n" {
		t.Errorf("exit %d, stdout %q", code, stdout.String())
	}
}

// assertOutput checks that got contains want, or is empty when want is empty,
// so a test also catches output written to the wrong stream.
func assertOutput(t *testing.T, stream, got, want string) {
	t.Helper()
	if want == "" {
		if got != "" {
			t.Errorf("%s = %q, want empty", stream, got)
		}
		return
	}
	if !strings.Contains(got, want) {
		t.Errorf("%s = %q, want it to contain %q", stream, got, want)
	}
}

func TestVersionFromBuildInfo(t *testing.T) {
	tests := []struct {
		name string
		info *debug.BuildInfo
		ok   bool
		want string
	}{
		{name: "no build info", info: nil, ok: false, want: "devel"},
		{name: "tagged release", info: &debug.BuildInfo{Main: debug.Module{Version: "v0.1.0"}}, ok: true, want: "v0.1.0"},
		{name: "local build", info: &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}}, ok: true, want: "devel"},
		{name: "empty version", info: &debug.BuildInfo{}, ok: true, want: "devel"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := VersionFromBuildInfo(tt.info, tt.ok); got != tt.want {
				t.Errorf("VersionFromBuildInfo() = %q, want %q", got, tt.want)
			}
		})
	}
}
