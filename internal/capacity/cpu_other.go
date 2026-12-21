//go:build !linux && !(darwin && cgo)

package capacity

import (
	"context"
	"errors"
	"fmt"
	"runtime"
)

// readCPUTicks cannot read the CPU here: macOS needs cgo for host_statistics,
// and other systems are not supported. A gate then falls back to the load cap.
func readCPUTicks(context.Context) (cpuTicks, error) {
	return cpuTicks{}, fmt.Errorf("read CPU idle on %s without cgo: %w", runtime.GOOS, errors.ErrUnsupported)
}
