package capacity

import (
	"context"
	"fmt"
	"os"
)

func readCPUTicks(context.Context) (cpuTicks, error) {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return cpuTicks{}, fmt.Errorf("read CPU idle: %w", err)
	}
	return parseProcStat(string(b))
}
