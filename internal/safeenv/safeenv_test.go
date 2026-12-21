package safeenv

import (
	"slices"
	"testing"
)

func TestWithout(t *testing.T) {
	base := []string{"HOME=/h", "LINEAR_API_KEY=x", "PATH=/bin", "GH_TOKEN=y", "GITHUB_TOKEN=z", "LINEAR_API_KEYS=keep", "EMPTY="}
	got := Without(base)
	want := []string{"HOME=/h", "PATH=/bin", "LINEAR_API_KEYS=keep", "EMPTY="}
	if !slices.Equal(got, want) {
		t.Errorf("Without() = %q, want %q", got, want)
	}
	if len(base) != 7 {
		t.Error("Without changed its input")
	}
}
