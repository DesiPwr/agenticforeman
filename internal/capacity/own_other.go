//go:build !unix

package capacity

import (
	"errors"
	"fmt"
	"runtime"
	"time"
)

// ownCPU cannot read afm's own CPU time here; none of it counts as idle.
func ownCPU() (time.Duration, error) {
	return 0, fmt.Errorf("read afm's own CPU time on %s: %w", runtime.GOOS, errors.ErrUnsupported)
}
