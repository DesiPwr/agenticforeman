package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestPackCheckCommand(t *testing.T) {
	var gotDir string
	var stdout, stderr bytes.Buffer
	a := App{Stdout: &stdout, Stderr: &stderr, PackCheckFn: func(_ context.Context, dir string, w io.Writer) error {
		gotDir = dir
		_, _ = io.WriteString(w, "passed")
		return nil
	}}
	if code := a.Run(context.Background(), []string{"pack", "check", "--pack", "/packs/acme"}); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if gotDir != "/packs/acme" || stdout.String() != "passed" {
		t.Errorf("checked %q, printed %q", gotDir, stdout.String())
	}
}

func TestPackCheckCommandErrors(t *testing.T) {
	failing := func(context.Context, string, io.Writer) error {
		return errors.Join(errors.New(`ready status "Todo" is unknown`), errors.New(`done status "Done" is unknown`))
	}
	ok := func(context.Context, string, io.Writer) error { return nil }
	tests := []struct {
		name string
		fn   PackCheckFunc
		args []string
		code int
		want []string
	}{
		{"failures", failing, []string{"pack", "check", "--pack", "p"}, exitFailed, []string{"afm pack check", `"Todo"`, `"Done"`}},
		{"no pack", ok, []string{"pack", "check"}, exitUsage, []string{"--pack is required"}},
		{"no subcommand", ok, []string{"pack"}, exitUsage, []string{"afm pack check"}},
		{"unknown subcommand", ok, []string{"pack", "lint"}, exitUsage, []string{`"lint"`}},
		{"extra argument", ok, []string{"pack", "check", "--pack", "p", "x"}, exitUsage, []string{`"x"`}},
		{"bad flag", ok, []string{"pack", "check", "--nope"}, exitUsage, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stderr bytes.Buffer
			a := App{Stdout: io.Discard, Stderr: &stderr, PackCheckFn: tt.fn}
			if code := a.Run(context.Background(), tt.args); code != tt.code {
				t.Errorf("exit %d, want %d; stderr %q", code, tt.code, stderr.String())
			}
			for _, w := range tt.want {
				if !strings.Contains(stderr.String(), w) {
					t.Errorf("stderr %q does not say %s", stderr.String(), w)
				}
			}
		})
	}
}
