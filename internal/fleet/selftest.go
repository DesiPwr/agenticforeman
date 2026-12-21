package fleet

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/disk"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// DefaultMinMemory is the free memory a worker needs to build: one stack
// and its builder.
const DefaultMinMemory = 2 << 30

// SelfTester tests a worker machine the way its builds use it: Docker
// answers, a container starts (the smallest stack), and the disk and
// memory are there. Docker is the docker command (empty is "docker") and
// Image the image started (empty is disk.ProbeImage); Dir is the disk
// checked (empty is the home directory); MinDisk and MinMemory are the
// least free bytes that pass (zero is disk.DefaultHostMin and
// DefaultMinMemory). Disk and Memory read free bytes; nil reads this
// machine.
type SelfTester struct {
	Docker    string
	Image     string
	Dir       string
	MinDisk   int64
	MinMemory int64
	Disk      func(ctx context.Context, dir string) (int64, error)
	Memory    func(ctx context.Context) (int64, error)
}

// Run runs every check, each saying what it found.
func (s SelfTester) Run(ctx context.Context) []workerproto.Check {
	docker := s.docker(ctx)
	stack := workerproto.Check{Name: CheckStack, Detail: "not tried: Docker does not answer"}
	if docker.OK {
		stack = s.stack(ctx)
	}
	return []workerproto.Check{docker, stack, s.disk(ctx), s.memory(ctx)}
}

func (s SelfTester) run(ctx context.Context, args ...string) (string, error) {
	//nolint:gosec // G204: the docker command the worker's owner set, with fixed arguments
	out, err := exec.CommandContext(ctx, cmp.Or(s.Docker, "docker"), args...).CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		return "", fmt.Errorf("%s: %w", cmp.Or(firstLine(text), "no output"), err)
	}
	return text, nil
}

func (s SelfTester) docker(ctx context.Context) workerproto.Check {
	v, err := s.run(ctx, "version", "--format", "{{.Server.Version}}")
	if err != nil {
		return workerproto.Check{Name: CheckDocker, Detail: err.Error()}
	}
	return workerproto.Check{Name: CheckDocker, OK: true, Detail: "Docker " + firstLine(v)}
}

func (s SelfTester) stack(ctx context.Context) workerproto.Check {
	image := cmp.Or(s.Image, disk.ProbeImage)
	if _, err := s.run(ctx, "run", "--rm", "--network", "none", image, "true"); err != nil {
		return workerproto.Check{Name: CheckStack, Detail: fmt.Sprintf("%s did not start: %v", image, err)}
	}
	return workerproto.Check{Name: CheckStack, OK: true, Detail: image + " started"}
}

func (s SelfTester) disk(ctx context.Context) workerproto.Check {
	dir := s.Dir
	if dir == "" {
		dir, _ = os.UserHomeDir()
	}
	read := s.Disk
	if read == nil {
		read = func(ctx context.Context, dir string) (int64, error) {
			sp, err := disk.Reader{Path: dir}.Read(ctx)
			return sp.HostFree, err //nolint:wrapcheck // the reader names the path
		}
	}
	return enough(ctx, CheckDisk, func(ctx context.Context) (int64, error) { return read(ctx, dir) }, cmp.Or(s.MinDisk, disk.DefaultHostMin))
}

func (s SelfTester) memory(ctx context.Context) workerproto.Check {
	read := s.Memory
	if read == nil {
		read = func(ctx context.Context) (int64, error) {
			m, err := capacity.System{}.Read(ctx)
			return m.FreeMemory, err //nolint:wrapcheck // the probe says what it read
		}
	}
	return enough(ctx, CheckMemory, read, cmp.Or(s.MinMemory, DefaultMinMemory))
}

// enough checks that read finds at least least bytes free.
func enough(ctx context.Context, name string, read func(context.Context) (int64, error), least int64) workerproto.Check {
	free, err := read(ctx)
	if err != nil {
		return workerproto.Check{Name: name, Detail: err.Error()}
	}
	detail := fmt.Sprintf("%s free, %s needed", disk.FormatGB(free), disk.FormatGB(least))
	return workerproto.Check{Name: name, OK: free >= least, Detail: detail}
}

// firstLine is s up to its first newline.
func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}
