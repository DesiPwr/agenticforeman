package sandbox

import (
	"reflect"
	"slices"
	"testing"
)

// twoServices is the shape that needs a shared namespace: tests reach the
// database and the API at fixed localhost ports, and the API finds the
// database by its service name.
const twoServices = `{
  "services": {
    "postgres": {
      "image": "postgres:16-alpine",
      "container_name": "dev-postgres",
      "ports": [{"mode": "ingress", "target": 5432, "published": "5432", "protocol": "tcp"}],
      "networks": {"default": {"aliases": ["db"]}},
      "healthcheck": {"test": ["CMD", "pg_isready"]}
    },
    "api": {
      "build": {"context": "/wt/dev-1"},
      "hostname": "api-host",
      "ports": [{"mode": "ingress", "target": 9093, "published": "9093", "protocol": "tcp"}],
      "extra_hosts": ["host.docker.internal=host-gateway"],
      "links": ["postgres"],
      "environment": {"DB_HOST": "postgres"}
    },
    "sidecar": {"image": "busybox", "network_mode": "service:api"}
  },
  "networks": {"default": {"name": "afm17-dev-1_default"}}
}`

func namespaced(t *testing.T, setup string, ns Runner) map[string]any {
	t.Helper()
	cfg, err := isolate(decode(t, twoServices), "afm17-dev-1", setup)
	if err != nil {
		t.Fatalf("isolate: %v", err)
	}
	if err := intoNamespace(cfg, "afm17-dev-1", "/wt/dev-1", "/wt/dev-1/.git", ns); err != nil {
		t.Fatalf("intoNamespace: %v", err)
	}
	return cfg
}

func TestNamespacePutsEveryServiceInOneNetworkWithNothingPublished(t *testing.T) {
	cfg := namespaced(t, "api", Runner{Image: "golang:1.25"})
	for _, name := range []string{"postgres", "api", "sidecar", setupService, checkService} {
		svc := service(t, cfg, name)
		if svc["network_mode"] != "service:"+nsService {
			t.Errorf("%s network_mode = %v, want service:%s", name, svc["network_mode"], nsService)
		}
		for _, key := range []string{"ports", "networks", "extra_hosts", "links", "hostname", "container_name"} {
			if _, ok := svc[key]; ok {
				t.Errorf("%s keeps %s, which a shared namespace refuses or would publish: %v", name, key, svc[key])
			}
		}
	}
	if got := service(t, cfg, "api")["environment"]; !reflect.DeepEqual(got, map[string]any{"DB_HOST": "postgres"}) {
		t.Errorf("api environment = %v, want it untouched", got)
	}
}

func TestNamespaceAnswersEveryServiceNameOnLocalhost(t *testing.T) {
	cfg := namespaced(t, "", Runner{Image: "golang:1.25"})
	ns := service(t, cfg, nsService)
	if ns["image"] != "golang:1.25" {
		t.Errorf("namespace image = %v, want the runner's, already pulled", ns["image"])
	}
	hosts, _ := ns["extra_hosts"].([]any)
	for _, name := range []string{"api", "api-host", "db", "postgres", "sidecar"} {
		if !slices.Contains(hosts, any(name+":127.0.0.1")) {
			t.Errorf("namespace hosts %v do not map %s to localhost", hosts, name)
		}
	}
	if got := ns["networks"]; !reflect.DeepEqual(got, map[string]any{setupNetwork: nil}) {
		t.Errorf("namespace networks = %v, want only the internal one, with no route to the host", got)
	}
	if _, ok := ns["ports"]; ok {
		t.Error("the namespace publishes ports")
	}
}

func TestNamespaceCheckRunnerMountsTheWorktreeAndASharedCache(t *testing.T) {
	cfg := namespaced(t, "", Runner{Image: "golang:1.25"})
	run := service(t, cfg, checkService)
	if run["image"] != "golang:1.25" || run["working_dir"] != "/wt/dev-1" {
		t.Errorf("runner image %v in %v, want golang:1.25 in the worktree", run["image"], run["working_dir"])
	}
	if got := run["profiles"]; !reflect.DeepEqual(got, []any{checkService}) {
		t.Errorf("runner profiles = %v, want it kept out of up", got)
	}
	vols, _ := run["volumes"].([]any)
	want := []any{
		map[string]any{"type": "bind", "source": "/wt/dev-1", "target": "/wt/dev-1"},
		map[string]any{"type": "volume", "source": cacheVolume, "target": cacheDir},
	}
	if !reflect.DeepEqual(vols, want) {
		t.Errorf("runner volumes = %v, want %v", vols, want)
	}
	env, _ := run["environment"].(map[string]any)
	if env["GOMODCACHE"] != cacheDir+"/go/mod" || env["GOCACHE"] != cacheDir+"/go/build" {
		t.Errorf("runner environment = %v, want Go's caches in the shared volume", env)
	}
	if env["GIT_CONFIG_COUNT"] != "1" || env["GIT_CONFIG_KEY_0"] != "safe.directory" || env["GIT_CONFIG_VALUE_0"] != "/wt/dev-1" {
		t.Errorf("runner environment = %v, want git to trust the worktree, which the runner's user may not own", env)
	}
	cache := cfg["volumes"].(map[string]any)[cacheVolume]
	if !reflect.DeepEqual(cache, map[string]any{"external": true, "name": cacheVolume}) {
		t.Errorf("cache volume = %v, want one external volume every ticket shares, which down never removes", cache)
	}
}

// A worktree's .git is a file naming the main clone's git directory, which
// lies outside the worktree: without it git fails in the runner, and a
// targeted check sees no changed paths.
func TestNamespaceCheckRunnerMountsAWorktreesGitDirReadOnly(t *testing.T) {
	tests := []struct {
		name, gitDir string
		want         []any
	}{
		{name: "a worktree of another clone", gitDir: "/repo/.git", want: []any{
			map[string]any{"type": "bind", "source": "/repo/.git", "target": "/repo/.git", "read_only": true},
		}},
		{name: "a clone whose git dir it already mounts", gitDir: "/wt/dev-1/.git"},
		{name: "no git dir", gitDir: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := isolate(decode(t, twoServices), "afm17-dev-1", "")
			if err != nil {
				t.Fatalf("isolate: %v", err)
			}
			if err := intoNamespace(cfg, "afm17-dev-1", "/wt/dev-1", tt.gitDir, Runner{Image: "golang:1.25"}); err != nil {
				t.Fatalf("intoNamespace: %v", err)
			}
			vols, _ := service(t, cfg, checkService)["volumes"].([]any)
			want := append([]any{
				map[string]any{"type": "bind", "source": "/wt/dev-1", "target": "/wt/dev-1"},
				map[string]any{"type": "volume", "source": cacheVolume, "target": cacheDir},
			}, tt.want...)
			if !reflect.DeepEqual(vols, want) {
				t.Errorf("runner volumes = %v, want %v", vols, want)
			}
		})
	}
}

func TestNamespaceEgressIsTheProjectsOwnNetwork(t *testing.T) {
	cfg := namespaced(t, "", Runner{Image: "golang:1.25", Egress: true})
	nets := service(t, cfg, nsService)["networks"].(map[string]any)
	if _, ok := nets[egressNetwork]; !ok {
		t.Errorf("namespace networks = %v, want the egress network too", nets)
	}
	egress := cfg["networks"].(map[string]any)[egressNetwork]
	if !reflect.DeepEqual(egress, map[string]any{"name": "afm17-dev-1_" + egressNetwork}) {
		t.Errorf("egress network = %v, want one of this project's own", egress)
	}
}

func TestNamespaceRefuses(t *testing.T) {
	tests := []struct{ name, config string }{
		{name: "two services on one port", config: `{"services":{
			"a":{"image":"x","ports":[{"target":8080}]},
			"b":{"image":"y","expose":["8080"]}}}`},
		{name: "a service named like the namespace", config: `{"services":{"afm-ns":{"image":"x"}}}`},
		{name: "a service named like the runner", config: `{"services":{"afm-check":{"image":"x"}}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := isolate(decode(t, tt.config), "p", "")
			if err != nil {
				t.Fatalf("isolate: %v", err)
			}
			if err := intoNamespace(cfg, "p", "/wt", "/wt/.git", Runner{Image: "golang:1.25"}); err == nil {
				t.Error("intoNamespace succeeded, want an error")
			}
		})
	}
	cfg, _ := isolate(decode(t, twoServices), "p", "")
	if err := intoNamespace(cfg, "p", "/wt", "/wt/.git", Runner{}); err == nil {
		t.Error("intoNamespace with no runner image succeeded")
	}
}
