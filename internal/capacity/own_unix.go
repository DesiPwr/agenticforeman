//go:build unix

package capacity

import (
	"fmt"
	"syscall"
	"time"
)

// ownCPU is the CPU time afm's own process has used, user and system,
// without the agents and checks it starts, which are its children.
func ownCPU() (time.Duration, error) {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		return 0, fmt.Errorf("read afm's own CPU time: %w", err)
	}
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano()), nil
}
