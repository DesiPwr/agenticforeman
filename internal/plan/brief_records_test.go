package plan

import (
	"strings"
	"testing"
)

func TestNewestRecordsKeepsTheNewestThatFit(t *testing.T) {
	line := func(c string) string { return strings.Repeat(c, maxRecordsChars/2-1) + "\n" }

	all := newestRecords([]string{line("a"), line("b")})
	if all != line("a")+line("b") {
		t.Fatalf("records that fit were cut: %d chars", len(all))
	}

	got := newestRecords([]string{line("a"), line("b"), line("c")})
	want := "(1 older records are left out to keep this short)\n" + line("b") + line("c")
	if got != want {
		t.Fatalf("got %d chars starting %q", len(got), got[:60])
	}
}
