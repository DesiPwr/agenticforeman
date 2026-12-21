package sandbox

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
)

// afm adds one service and one network to every stack it runs. The network
// is internal: Docker gives it no route out, so setup on it reaches only the
// project's own services, never the host, another project or the internet.
const (
	setupService = "afm-setup"
	setupNetwork = "afm-setup"
)

// isolate rewrites a stack's resolved Compose config so copies of it can run
// side by side: every port is published on an ephemeral 127.0.0.1 port, no
// container has a fixed name, and nothing joins a network or volume shared
// with other projects. When setup names a service, a copy of it is added as
// afm-setup, on the internal network only, kept out of `up` by a profile.
func isolate(cfg map[string]any, project, setup string) (map[string]any, error) {
	services, _ := cfg["services"].(map[string]any)
	if len(services) == 0 {
		return nil, errors.New("the stack has no services")
	}
	if _, ok := services[setupService]; ok {
		return nil, fmt.Errorf("the stack already has a service named %s, which afm uses for setup", setupService)
	}
	if err := setupContained(setup, services[setup]); err != nil {
		return nil, err
	}
	for _, kind := range []string{"networks", "volumes"} {
		if err := noExternal(cfg, kind); err != nil {
			return nil, err
		}
	}
	for _, name := range slices.Sorted(maps.Keys(services)) {
		svc, ok := services[name].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("service %s is not a mapping", name)
		}
		if err := isolateService(name, svc); err != nil {
			return nil, err
		}
	}
	if setup != "" {
		src, ok := services[setup].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("setup service %s is not in the stack", setup)
		}
		services[setupService] = setupFrom(src)
	}
	nets, _ := cfg["networks"].(map[string]any)
	if nets == nil {
		nets = map[string]any{}
	}
	nets[setupNetwork] = map[string]any{"name": project + "_" + setupNetwork, "internal": true}
	cfg["networks"] = nets
	cfg["name"] = project
	return cfg, nil
}

// noExternal refuses networks and volumes made outside the project: another
// ticket's stack could share them, and with them its database.
func noExternal(cfg map[string]any, kind string) error {
	entries, _ := cfg[kind].(map[string]any)
	for _, name := range slices.Sorted(maps.Keys(entries)) {
		if e, ok := entries[name].(map[string]any); ok && e["external"] == true {
			return fmt.Errorf("%s %s is external, so shared with other projects", strings.TrimSuffix(kind, "s"), name)
		}
	}
	return nil
}

func isolateService(name string, svc map[string]any) error {
	mode, _ := svc["network_mode"].(string)
	if mode != "" && !strings.HasPrefix(mode, "service:") {
		return fmt.Errorf("service %s uses network_mode %q, which reaches outside its project", name, mode)
	}
	delete(svc, "container_name")
	if err := ephemeralPorts(name, svc); err != nil {
		return err
	}
	if mode != "" {
		// It shares another service's network, which is already isolated.
		return nil
	}
	nets, err := serviceNetworks(name, svc["networks"])
	if err != nil {
		return err
	}
	nets[setupNetwork] = nil
	svc["networks"] = nets
	return nil
}

// ephemeralPorts publishes every port on 127.0.0.1 with no fixed host port,
// so Docker picks a free one for each copy of the stack.
func ephemeralPorts(name string, svc map[string]any) error {
	ports, _ := svc["ports"].([]any)
	for _, p := range ports {
		port, ok := p.(map[string]any)
		if !ok {
			return fmt.Errorf("service %s has a port Compose did not resolve: %v", name, p)
		}
		port["host_ip"] = "127.0.0.1"
		delete(port, "published")
	}
	return nil
}

// serviceNetworks reads a service's networks in either Compose form. A
// service that names none is on the project's default network.
func serviceNetworks(name string, v any) (map[string]any, error) {
	switch nets := v.(type) {
	case nil:
		return map[string]any{"default": nil}, nil
	case map[string]any:
		return nets, nil
	case []any:
		out := map[string]any{}
		for _, n := range nets {
			s, ok := n.(string)
			if !ok {
				return nil, fmt.Errorf("service %s has a network that is not a name: %v", name, n)
			}
			out[s] = nil
		}
		return out, nil
	}
	return nil, fmt.Errorf("service %s has networks Compose did not resolve: %v", name, v)
}

// setupContained refuses a setup service with any setting that escapes the
// internal network afm puts it on: privileged, the Docker socket (which runs
// containers anywhere), the host network, added capabilities, or another
// service's mounts.
func setupContained(name string, v any) error {
	svc, ok := v.(map[string]any)
	if name == "" || !ok {
		return nil // no setup, or isolate reports a missing or malformed service
	}
	refuse := func(setting string) error {
		return fmt.Errorf("setup service %s sets %s, which escapes its project's network", name, setting)
	}
	if svc["privileged"] == true {
		return refuse("privileged")
	}
	if mode, _ := svc["network_mode"].(string); mode == "host" {
		return refuse(`network_mode "host"`)
	}
	if caps, _ := svc["cap_add"].([]any); len(caps) > 0 {
		return refuse(fmt.Sprintf("cap_add %v", caps))
	}
	// volumes_from copies another service's or container's mounts, which are
	// not checked here and may include the Docker socket.
	if from, _ := svc["volumes_from"].([]any); len(from) > 0 {
		return refuse(fmt.Sprintf("volumes_from %v", from))
	}
	vols, _ := svc["volumes"].([]any)
	for _, vol := range vols {
		if src := volumeSource(vol); strings.HasSuffix(src, "docker.sock") {
			return refuse("a volume mounting " + src)
		}
	}
	return nil
}

// volumeSource is a volume's host side, in Compose's long or short form.
func volumeSource(v any) string {
	switch vol := v.(type) {
	case map[string]any:
		src, _ := vol["source"].(string)
		return src
	case string:
		src, _, _ := strings.Cut(vol, ":")
		return src
	}
	return ""
}

// setupFrom copies a service for running setup: same image or build,
// environment and volumes, but only on the internal network, with nothing
// published and no route to the host.
func setupFrom(src map[string]any) map[string]any {
	svc := maps.Clone(src)
	for _, key := range []string{"ports", "depends_on", "extra_hosts", "container_name", "healthcheck", "network_mode", "links", "external_links"} {
		delete(svc, key)
	}
	svc["networks"] = map[string]any{setupNetwork: nil}
	svc["profiles"] = []any{setupService}
	return svc
}

// Endpoint is one published port of a sandbox's stack.
type Endpoint struct {
	Service string // Compose service
	Port    int    // port inside the container
	Host    string // "localhost:<port>", answered on IPv4 and IPv6
}

type psEntry struct {
	Service    string
	State      string // running, exited and the like
	Health     string // healthy, unhealthy, starting, or empty with no health check
	Publishers []struct {
		URL           string
		TargetPort    int
		PublishedPort int
		Protocol      string
	}
}

// parsePS reads `docker compose ps --format json`, which newer Compose
// prints one object per line and older Compose as one array.
func parsePS(out string) ([]Endpoint, error) {
	entries, err := decodePS(strings.TrimSpace(out))
	if err != nil {
		return nil, fmt.Errorf("read compose ps: %w", err)
	}
	return endpoints(entries), nil
}

func decodePS(out string) ([]psEntry, error) {
	var entries []psEntry
	if strings.HasPrefix(out, "[") {
		err := json.Unmarshal([]byte(out), &entries)
		return entries, err //nolint:wrapcheck // parsePS wraps
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(out)))
	for {
		var e psEntry
		err := dec.Decode(&e)
		if errors.Is(err, io.EOF) {
			return entries, nil
		}
		if err != nil {
			return nil, err //nolint:wrapcheck // parsePS wraps
		}
		entries = append(entries, e)
	}
}

// endpoints keeps the published TCP ports, once each, in a stable order.
func endpoints(entries []psEntry) []Endpoint {
	var eps []Endpoint
	for _, e := range entries {
		for _, p := range e.Publishers {
			if p.PublishedPort == 0 || (p.Protocol != "" && p.Protocol != "tcp") {
				continue
			}
			ep := Endpoint{Service: e.Service, Port: p.TargetPort, Host: fmt.Sprintf("localhost:%d", p.PublishedPort)}
			if !slices.Contains(eps, ep) {
				eps = append(eps, ep)
			}
		}
	}
	slices.SortFunc(eps, func(a, b Endpoint) int {
		if c := strings.Compare(a.Service, b.Service); c != 0 {
			return c
		}
		return a.Port - b.Port
	})
	return eps
}

// projectName is "<run>-<ticket>" in the characters Compose allows in a
// project name: lower case letters, digits, dashes and underscores, starting
// with a letter or digit.
func projectName(run, key string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(run + "-" + key) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
			dash = false
			continue
		}
		if !dash {
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.TrimLeft(b.String(), "-_")
}
