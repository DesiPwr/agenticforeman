package resources

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	goruntime "runtime"
	"strconv"
	"strings"
)

// runFunc runs a command and returns its standard output.
type runFunc func(ctx context.Context, name string, args ...string) (string, error)

func runCommand(ctx context.Context, name string, args ...string) (string, error) {
	//nolint:gosec // G204: only ps, docker and sysctl, with afm's own arguments.
	out, err := exec.CommandContext(ctx, name, args...).Output()
	if err != nil {
		return "", fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return string(out), nil
}

// PS reads the process table with ps, which macOS and Linux both have, with
// the same columns. RSS is in KiB on both.
type PS struct{ run runFunc }

// Processes lists every process's group, resident memory and CPU.
func (p PS) Processes(ctx context.Context) ([]Process, error) {
	run := p.run
	if run == nil {
		run = runCommand
	}
	out, err := run(ctx, "ps", "-A", "-o", "pgid=,rss=,%cpu=")
	if err != nil {
		return nil, err
	}
	return parsePS(out)
}

func parsePS(out string) ([]Process, error) {
	var rows []Process
	for line := range strings.Lines(out) {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if len(f) != 3 {
			return nil, fmt.Errorf("ps line %q is not group, memory and CPU", strings.TrimSpace(line))
		}
		pgid, err1 := strconv.Atoi(f[0])
		rss, err2 := strconv.ParseInt(f[1], 10, 64)
		// Some locales print the CPU with a decimal comma.
		cpu, err3 := strconv.ParseFloat(strings.Replace(f[2], ",", ".", 1), 64)
		if err1 != nil || err2 != nil || err3 != nil {
			return nil, fmt.Errorf("ps line %q is not numbers", strings.TrimSpace(line))
		}
		rows = append(rows, Process{PGID: pgid, Usage: Usage{CPUPercent: cpu, MemoryBytes: rss << 10}})
	}
	return rows, nil
}

// Docker reads Compose containers with the docker CLI.
type Docker struct{ run runFunc }

// Stacks finds the containers of the named projects by Compose's own label,
// then reads them all with one docker stats call.
func (d Docker) Stacks(ctx context.Context, projects []string) (map[string]Usage, error) {
	out := map[string]Usage{}
	if len(projects) == 0 {
		return out, nil
	}
	run := d.run
	if run == nil {
		run = runCommand
	}
	projectOf, err := containers(ctx, run, projects)
	if err != nil || len(projectOf) == 0 {
		return out, err
	}
	args := []string{"stats", "--no-stream", "--format", "{{.Container}}\t{{.CPUPerc}}\t{{.MemUsage}}"}
	for id := range projectOf {
		args = append(args, id)
	}
	stats, err := run(ctx, "docker", args...)
	if err != nil {
		return nil, err
	}
	for line := range strings.Lines(stats) {
		f := strings.Split(strings.TrimSpace(line), "\t")
		if len(f) != 3 {
			continue
		}
		u, err := parseStats(f[1], f[2])
		if err != nil {
			return nil, err
		}
		p := projectOf[f[0]]
		if p != "" {
			out[p] = out[p].plus(u)
		}
	}
	return out, nil
}

// containers maps each running container of the named projects to its
// project, by the label Compose puts on every container it starts.
func containers(ctx context.Context, run runFunc, projects []string) (map[string]string, error) {
	want := map[string]bool{}
	for _, p := range projects {
		want[p] = true
	}
	ps, err := run(ctx, "docker", "ps", "--filter", "label=com.docker.compose.project",
		"--format", `{{.ID}}	{{.Label "com.docker.compose.project"}}`)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for line := range strings.Lines(ps) {
		id, project, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if ok && want[project] {
			out[id] = project
		}
	}
	return out, nil
}

func parseStats(cpu, mem string) (Usage, error) {
	c, err := strconv.ParseFloat(strings.TrimSuffix(cpu, "%"), 64)
	if err != nil {
		return Usage{}, fmt.Errorf("docker stats CPU %q is not a percent", cpu)
	}
	m, err := parseMemUsage(mem)
	if err != nil {
		return Usage{}, err
	}
	return Usage{CPUPercent: c, MemoryBytes: m}, nil
}

// units are docker's memory units, longest first so "MiB" is not read as
// "B".
var units = []struct {
	suffix string
	size   float64
}{
	{"KiB", 1 << 10}, {"MiB", 1 << 20}, {"GiB", 1 << 30}, {"TiB", 1 << 40},
	{"kB", 1e3}, {"KB", 1e3}, {"MB", 1e6}, {"GB", 1e9}, {"TB", 1e12},
	{"B", 1},
}

// ParseMemUsage reads the used half of docker's "12.5MiB / 7.6GiB", as the
// sandbox reads one check container's.
func ParseMemUsage(s string) (int64, error) { return parseMemUsage(s) }

// parseMemUsage reads the used half of docker's "12.5MiB / 7.6GiB".
func parseMemUsage(s string) (int64, error) {
	used, _, _ := strings.Cut(s, "/")
	used = strings.TrimSpace(used)
	for _, u := range units {
		n, ok := strings.CutSuffix(used, u.suffix)
		if !ok {
			continue
		}
		v, err := strconv.ParseFloat(n, 64)
		if err != nil {
			break
		}
		return int64(v * u.size), nil
	}
	return 0, fmt.Errorf("docker memory %q is not a size", s)
}

// MemoryTotal is the machine's memory in bytes, or zero when the OS would
// not say.
func MemoryTotal(ctx context.Context) int64 {
	switch goruntime.GOOS {
	case "darwin":
		out, err := runCommand(ctx, "sysctl", "-n", "hw.memsize")
		if err != nil {
			return 0
		}
		n, _ := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
		return n
	case "linux":
		return memInfoTotal("/proc/meminfo")
	}
	return 0
}

func memInfoTotal(path string) int64 {
	f, err := os.Open(path) //nolint:gosec // G304: a fixed file of the OS
	if err != nil {
		return 0
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		rest, ok := strings.CutPrefix(sc.Text(), "MemTotal:")
		if !ok {
			continue
		}
		kb, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimSpace(rest), " kB"), 10, 64)
		if err != nil {
			return 0
		}
		return kb << 10
	}
	return 0
}
