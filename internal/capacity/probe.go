package capacity

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

// System reads the machine afm runs on: /proc on Linux, vm_stat and sysctl
// on macOS. On any other OS it returns errors.ErrUnsupported. CPU, when set,
// measures CPU idle; without it, or where it cannot read the CPU, CPU idle
// is Unknown.
type System struct {
	CPU *CPUMeter
}

// Read returns free memory, the 5-minute load average and CPU idle.
func (s System) Read(ctx context.Context) (Machine, error) {
	var m Machine
	var err error
	switch runtime.GOOS {
	case "linux":
		m, err = readLinux()
	case "darwin":
		m, err = readDarwin(ctx)
	default:
		return Machine{}, fmt.Errorf("read capacity on %s: %w", runtime.GOOS, errors.ErrUnsupported)
	}
	if err != nil {
		return Machine{}, err
	}
	m.CPUIdle = Unknown
	if s.CPU == nil {
		return m, nil
	}
	idle, err := s.CPU.Idle(ctx)
	switch {
	case errors.Is(err, errors.ErrUnsupported):
	case err != nil:
		return Machine{}, err
	default:
		m.CPUIdle, m.OwnCPU = idle, s.CPU.Own()
	}
	return m, nil
}

func readLinux() (Machine, error) {
	mem, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return Machine{}, fmt.Errorf("read memory: %w", err)
	}
	free, err := parseMeminfo(string(mem))
	if err != nil {
		return Machine{}, err
	}
	load, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return Machine{}, fmt.Errorf("read load average: %w", err)
	}
	avg, err := parseLoad(string(load))
	return Machine{FreeMemory: free, Load: avg}, err
}

func readDarwin(ctx context.Context) (Machine, error) {
	vm, err := exec.CommandContext(ctx, "vm_stat").Output()
	if err != nil {
		return Machine{}, fmt.Errorf("vm_stat: %w", err)
	}
	free, err := parseVMStat(string(vm))
	if err != nil {
		return Machine{}, err
	}
	load, err := exec.CommandContext(ctx, "sysctl", "-n", "vm.loadavg").Output()
	if err != nil {
		return Machine{}, fmt.Errorf("sysctl vm.loadavg: %w", err)
	}
	avg, err := parseLoad(string(load))
	return Machine{FreeMemory: free, Load: avg}, err
}

// parseMeminfo reads MemAvailable, the kernel's own estimate of memory a new
// process can take without swapping.
func parseMeminfo(s string) (int64, error) {
	sc := bufio.NewScanner(strings.NewReader(s))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 2 || f[0] != "MemAvailable:" {
			continue
		}
		kb, err := strconv.ParseInt(f[1], 10, 64)
		if err != nil {
			return 0, fmt.Errorf("read MemAvailable: %w", err)
		}
		return kb * 1024, nil
	}
	return 0, errors.New("read memory: no MemAvailable in /proc/meminfo")
}

var pageSize = regexp.MustCompile(`page size of (\d+) bytes`)

// parseVMStat counts free, inactive, speculative and purgeable pages: what
// macOS hands a new process before it swaps. Free alone reads near zero on
// a Mac that is not short of memory, as macOS keeps the rest in use.
func parseVMStat(s string) (int64, error) {
	m := pageSize.FindStringSubmatch(s)
	if m == nil {
		return 0, errors.New("vm_stat: no page size")
	}
	page, _ := strconv.ParseInt(m[1], 10, 64) // the pattern matched digits only
	var pages int64
	found := false
	for _, line := range strings.Split(s, "\n") {
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		switch name {
		case "Pages free", "Pages inactive", "Pages speculative", "Pages purgeable":
			n, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimSpace(value), "."), 10, 64)
			if err != nil {
				return 0, fmt.Errorf("vm_stat %s: %w", name, err)
			}
			pages += n
			found = found || name == "Pages free"
		}
	}
	if !found {
		return 0, errors.New("vm_stat: no free pages")
	}
	return pages * page, nil
}

// parseLoad reads the 5-minute load average from /proc/loadavg or from
// sysctl -n vm.loadavg, which wraps the same three numbers in braces.
func parseLoad(s string) (float64, error) {
	f := strings.Fields(strings.NewReplacer("{", " ", "}", " ").Replace(s))
	if len(f) < 3 {
		return 0, fmt.Errorf("read load average from %q: want three numbers", strings.TrimSpace(s))
	}
	v, err := strconv.ParseFloat(f[1], 64)
	if err != nil {
		return 0, fmt.Errorf("read load average: %w", err)
	}
	return v, nil
}
