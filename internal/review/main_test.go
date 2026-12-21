package review

import (
	"fmt"
	"os"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/gatenotes"
)

// TestMain keeps the gate folders the tests make out of the operator's own
// ~/.afm/gate.
func TestMain(m *testing.M) {
	os.Exit(run(m))
}

func run(m *testing.M) int {
	dir, err := os.MkdirTemp("", "afm-gate-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if err := os.Setenv(gatenotes.BaseEnv, dir); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return m.Run()
}
