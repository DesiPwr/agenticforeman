package sandbox

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// A stack with a check runner shares one network namespace: afm adds a
// container that holds it, and every service, setup and the runner join it.
// Inside, each service answers on localhost at its own container port, as
// tests that hard-code localhost:5432 expect, and nothing is published on
// the host, so two tickets' stacks never clash.
const (
	nsService     = "afm-ns"
	checkService  = "afm-check"
	egressNetwork = "afm-egress"
	// cacheVolume holds module and build caches every ticket's runner
	// shares. It is external, so no project's down removes it.
	cacheVolume = "afm-check-cache"
	cacheDir    = "/afm-cache"
)

// Runner is the container in-stack checks run in. Image is one the run
// names, such as a Go toolchain; it also holds the namespace, so it must
// have sh. With Egress the namespace also gets a route out, for module
// downloads, and through the host it can then reach this machine's own
// services too; without it, it reaches nothing but its own services.
type Runner struct {
	Image  string
	Egress bool
}

// hold keeps the namespace container running until it is stopped, with
// nothing but sh.
const hold = `trap 'exit 0' TERM INT; while :; do sleep 3600 & wait $!; done`

// intoNamespace moves an isolated stack's services into one namespace and
// adds the runner, which mounts the worktree at dir and the repo's git
// directory at gitDir.
func intoNamespace(cfg map[string]any, project, dir, gitDir string, r Runner) error {
	if strings.TrimSpace(r.Image) == "" {
		return errors.New("the check runner needs an image")
	}
	services, _ := cfg["services"].(map[string]any)
	for _, name := range []string{nsService, checkService} {
		if _, ok := services[name]; ok {
			return fmt.Errorf("the stack already has a service named %s, which afm uses for in-stack checks", name)
		}
	}
	if err := onePortEach(services); err != nil {
		return err
	}
	hosts := hostNames(services)
	for _, name := range slices.Sorted(maps.Keys(services)) {
		svc, _ := services[name].(map[string]any)
		for _, key := range []string{"ports", "networks", "extra_hosts", "links", "external_links", "hostname", "domainname",
			"dns", "dns_search", "dns_opt", "mac_address"} {
			delete(svc, key)
		}
		svc["network_mode"] = "service:" + nsService
	}
	services[nsService] = nsFrom(r, hosts)
	services[checkService] = runnerFrom(r, dir, gitDir)
	if r.Egress {
		nets, _ := cfg["networks"].(map[string]any)
		nets[egressNetwork] = map[string]any{"name": project + "_" + egressNetwork}
	}
	vols, _ := cfg["volumes"].(map[string]any)
	if vols == nil {
		vols = map[string]any{}
	}
	vols[cacheVolume] = map[string]any{"external": true, "name": cacheVolume}
	cfg["volumes"] = vols
	return nil
}

// nsFrom is the container holding the namespace. Every name a service was
// known by maps to localhost in its hosts file, which every container in
// the namespace shares, so DB_HOST: postgres still finds the database.
func nsFrom(r Runner, hosts []string) map[string]any {
	extra := make([]any, len(hosts))
	for i, h := range hosts {
		extra[i] = h + ":127.0.0.1"
	}
	nets := map[string]any{setupNetwork: nil}
	if r.Egress {
		nets[egressNetwork] = nil
	}
	return map[string]any{
		"image":       r.Image,
		"entrypoint":  []any{"sh", "-c", hold},
		"networks":    nets,
		"extra_hosts": extra,
	}
}

// runnerFrom is the check runner: the run's image in the namespace, in the
// worktree, with the shared caches. A profile keeps it out of up.
//
// A worktree's .git is a file naming the main clone's git directory, so
// that directory is mounted too, at the same path, or git fails in the
// runner and a check that asks git what changed sees nothing. It is read
// only: a check reads the clone's refs and objects but cannot change them.
// The runner's user rarely owns the files, so git is told the worktree is
// safe through command-scope config, which it honours for safe.directory.
func runnerFrom(r Runner, dir, gitDir string) map[string]any {
	vols := []any{
		map[string]any{"type": "bind", "source": dir, "target": dir},
		map[string]any{"type": "volume", "source": cacheVolume, "target": cacheDir},
	}
	if gitDir != "" && !within(gitDir, dir) {
		vols = append(vols, map[string]any{"type": "bind", "source": gitDir, "target": gitDir, "read_only": true})
	}
	return map[string]any{
		"image":        r.Image,
		"network_mode": "service:" + nsService,
		"working_dir":  dir,
		"volumes":      vols,
		"environment": map[string]any{
			"GOMODCACHE":         cacheDir + "/go/mod",
			"GOCACHE":            cacheDir + "/go/build",
			"XDG_CACHE_HOME":     cacheDir,
			"GIT_CONFIG_COUNT":   "1",
			"GIT_CONFIG_KEY_0":   "safe.directory",
			"GIT_CONFIG_VALUE_0": dir,
		},
		"profiles": []any{checkService},
	}
}

// within says whether path is dir or lies under it.
func within(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// hostNames are the names services are reached by: their own, their
// network aliases and their hostnames, once each and sorted.
func hostNames(services map[string]any) []string {
	var names []string
	add := func(n string) {
		if n != "" && !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	for name, v := range services {
		add(name)
		svc, _ := v.(map[string]any)
		if h, ok := svc["hostname"].(string); ok {
			add(h)
		}
		nets, _ := svc["networks"].(map[string]any)
		for _, n := range nets {
			net, _ := n.(map[string]any)
			aliases, _ := net["aliases"].([]any)
			for _, a := range aliases {
				if s, ok := a.(string); ok {
					add(s)
				}
			}
		}
	}
	slices.Sort(names)
	return names
}

// onePortEach refuses two services that listen on the same container port:
// in one namespace the second could not bind it.
func onePortEach(services map[string]any) error {
	owner := map[int]string{}
	for _, name := range slices.Sorted(maps.Keys(services)) {
		svc, _ := services[name].(map[string]any)
		for _, port := range containerPorts(svc) {
			if other, ok := owner[port]; ok && other != name {
				return fmt.Errorf("services %s and %s both listen on port %d, which one namespace cannot hold", other, name, port)
			}
			owner[port] = name
		}
	}
	return nil
}

// containerPorts are the ports a service says it listens on, from its
// ports and expose.
func containerPorts(svc map[string]any) []int {
	var out []int
	ports, _ := svc["ports"].([]any)
	for _, p := range ports {
		if port, ok := p.(map[string]any); ok {
			if n, ok := port["target"].(float64); ok {
				out = append(out, int(n))
			}
		}
	}
	expose, _ := svc["expose"].([]any)
	for _, e := range expose {
		s, _, _ := strings.Cut(fmt.Sprint(e), "/")
		if n, err := strconv.Atoi(s); err == nil {
			out = append(out, n)
		}
	}
	return out
}
