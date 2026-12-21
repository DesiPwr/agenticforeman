package resources

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// DockerMemory is Docker's memory limit and what every running container
// uses. On a Mac, Docker runs in a VM capped below the Mac's own memory.
type DockerMemory struct {
	TotalBytes int64 `json:"total_bytes"`
	UsedBytes  int64 `json:"used_bytes"`
}

// Memory reads Docker's limit with docker info and every running
// container's use with one docker stats call.
func (d Docker) Memory(ctx context.Context) (DockerMemory, error) {
	run := d.run
	if run == nil {
		run = runCommand
	}
	info, err := run(ctx, "docker", "info", "--format", "{{.MemTotal}}")
	if err != nil {
		return DockerMemory{}, err
	}
	total, err := strconv.ParseInt(strings.TrimSpace(info), 10, 64)
	if err != nil || total <= 0 {
		return DockerMemory{}, errors.Join(fmt.Errorf("docker info memory %q is not a size", strings.TrimSpace(info)), err)
	}
	stats, err := run(ctx, "docker", "stats", "--no-stream", "--format", "{{.MemUsage}}")
	if err != nil {
		return DockerMemory{}, err
	}
	out := DockerMemory{TotalBytes: total}
	for line := range strings.Lines(stats) {
		if strings.TrimSpace(line) == "" {
			continue
		}
		m, err := parseMemUsage(line)
		if err != nil {
			return DockerMemory{}, err
		}
		out.UsedBytes += m
	}
	return out, nil
}
