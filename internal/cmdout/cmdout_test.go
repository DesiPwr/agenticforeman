package cmdout

import (
	"strings"
	"testing"
)

func TestWhy(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		out  string
		want string
	}{
		{name: "empty", out: "", want: ""},
		{name: "colour codes go", out: "\x1b[31mfatal: no\x1b[0m", want: "fatal: no"},
		{name: "links go", out: "\x1b]8;;https://x\x07error: see log\x1b]8;;\x1b\\", want: "error: see log"},
		{name: "progress lines go", out: "step 1\rstep 2\rerror: broke", want: "error: broke"},
		{name: "no error lines keeps the last", out: "a\nb\nc\nd\ne\nf\ng\nh\ni", want: "d\ne\nf\ng\nh\ni"},
		{name: "keeps the last error lines", out: "error: one\nnoise\nerror: two\nnoise\nfailed three\nerror: failed to push some refs",
			want: "error: one\nerror: two\nfailed three\nerror: failed to push some refs"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := Why(tt.out); got != tt.want {
				t.Errorf("Why(%q) = %q, want %q", tt.out, got, tt.want)
			}
		})
	}
}

func TestWhyCapsALongLine(t *testing.T) {
	t.Parallel()
	got := Why("error: " + strings.Repeat("x", 3*whyBytes) + " the end")
	if len(got) > whyBytes+len("...") || !strings.HasPrefix(got, "...") || !strings.HasSuffix(got, "the end") {
		t.Errorf("Why = %d bytes, want at most %d, starting ... and ending with the end", len(got), whyBytes)
	}
}

func TestStrip(t *testing.T) {
	t.Parallel()
	if got := Strip("a\x1b[1;31mb\x1b[0m\nc"); got != "ab\nc" {
		t.Errorf("Strip = %q, want %q", got, "ab\nc")
	}
}

// Findings keeps what a refusing hook reported from its first error line
// on, for a builder to fix, without colour codes, progress noise or git's
// own push failure line.
func TestFindings(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		out  string
		want string
	}{
		{name: "empty", out: "", want: ""},
		{name: "from the first error line", out: "npm run precheck\r\x1b[34mscan 1\x1b[0m\rscan 2\n" +
			"\x1b[31mprobe: 2 new error(s)\x1b[0m\n  a.ts:1 Refactor this\n\n  b.ts:2 Refactor that\npre-push: blocked\n" +
			"error: failed to push some refs to 'origin'",
			want: "probe: 2 new error(s)\na.ts:1 Refactor this\nb.ts:2 Refactor that\npre-push: blocked"},
		{name: "no error line keeps the lines", out: "lint\nsrc/a.go:3 unused x\nerror: failed to push some refs to 'o'",
			want: "lint\nsrc/a.go:3 unused x"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := Findings(tt.out); got != tt.want {
				t.Errorf("Findings(%q) = %q, want %q", tt.out, got, tt.want)
			}
		})
	}
}

func TestFindingsKeepsTheEndOfALongReport(t *testing.T) {
	t.Parallel()
	got := Findings("error: start\n" + strings.Repeat("finding line\n", 2000) + "the end")
	if len(got) > findingsBytes+len("...") || !strings.HasPrefix(got, "...") || !strings.HasSuffix(got, "the end") {
		t.Errorf("Findings = %d bytes, want at most %d, starting ... and ending with the end", len(got), findingsBytes)
	}
}
