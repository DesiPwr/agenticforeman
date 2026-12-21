package sandbox

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestIsolateRefusesASetupServiceThatEscapes(t *testing.T) {
	tests := []struct {
		name, app, setting string
	}{
		{name: "privileged", app: `"privileged":true`, setting: "privileged"},
		{name: "docker socket", app: `"volumes":[{"type":"bind","source":"/var/run/docker.sock","target":"/var/run/docker.sock"}]`, setting: "docker.sock"},
		{name: "docker socket, short form", app: `"volumes":["/run/docker.sock:/var/run/docker.sock"]`, setting: "docker.sock"},
		{name: "host network", app: `"network_mode":"host"`, setting: "network_mode"},
		{name: "capabilities", app: `"cap_add":["NET_ADMIN"]`, setting: "cap_add"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := `{"services":{"db":{"image":"x"},"app":{"image":"y",` + tt.app + `}}}`
			_, err := isolate(decode(t, cfg), "p", "app")
			if err == nil {
				t.Fatal("isolate succeeded, want the setup service refused")
			}
			if !strings.Contains(err.Error(), tt.setting) || !strings.Contains(err.Error(), "setup service app") {
				t.Errorf("error %q does not name the setup service and %s", err, tt.setting)
			}
		})
	}
}

// volumes_from copies every mount of the named service or container, so a
// setup service using it could take the Docker socket from a service that is
// not checked as setup. Compose resolves extends, so an inherited
// volumes_from arrives on the setup service itself.
func TestIsolateRefusesASetupServiceTakingAnotherServicesVolumes(t *testing.T) {
	tests := []struct{ name, from string }{
		{name: "service", from: `"docker"`},
		{name: "service, prefixed", from: `"service:docker"`},
		{name: "container", from: `"container:docker-host"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := `{"services":{"docker":{"image":"x","volumes":["/var/run/docker.sock:/var/run/docker.sock"]},` +
				`"app":{"image":"y","volumes_from":[` + tt.from + `]}}}`
			_, err := isolate(decode(t, cfg), "p", "app")
			if err == nil {
				t.Fatal("isolate succeeded, want the setup service refused")
			}
			if !strings.Contains(err.Error(), "volumes_from") || !strings.Contains(err.Error(), "setup service app") {
				t.Errorf("error %q does not name the setup service and volumes_from", err)
			}
		})
	}
}

func TestIsolateAllowsAPlainSetupService(t *testing.T) {
	cfg := `{"services":{"db":{"image":"x"},"app":{"image":"y","privileged":false,"cap_add":[],` +
		`"volumes":[{"type":"bind","source":"/wt/dev-1","target":"/src"},"/wt/dev-1/data:/data"]}}}`
	if _, err := isolate(decode(t, cfg), "p", "app"); err != nil {
		t.Errorf("isolate: %v", err)
	}
}

func TestCreateRefusesAnEscapingSetupServiceBeforeTheStackStarts(t *testing.T) {
	f := newFixture(t)
	d := &fakeDocker{config: `{"services":{"db":{"image":"x"},"app":{"image":"y","privileged":true}}}`}
	m := f.stackManager(t, d, Stack{SetupService: "app", Setup: []string{"make", "migrate"}})
	_, err := m.Create(context.Background(), "DEV-12", "escape")
	if err == nil || !strings.Contains(err.Error(), "privileged") {
		t.Fatalf("Create = %v, want a refusal naming privileged", err)
	}
	if got := count(d.commands(), "afm17-dev-12 up"); got != 0 {
		t.Errorf("stack started %d times, want never", got)
	}
}

func TestReclaimRemovesAStackAnEarlierRunLeft(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	d := &fakeDocker{config: sampleConfig}
	start := time.Unix(1795000000, 0)
	earlier, err := New(Config{Repo: f.operator, Root: f.root, Base: "main", Remote: "origin", Run: "afm3", Stack: &Stack{}, Docker: d})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(earlier.Close)
	earlier.now = func() time.Time { return start }
	sb := committedSandbox(t, earlier, "DEV-5")
	if _, err := earlier.Fail(ctx, sb); err != nil {
		t.Fatal(err)
	}

	m := f.stackManager(t, d, Stack{})
	m.now = func() time.Time { return start.Add(8 * 24 * time.Hour) }
	got, err := m.Reclaim(ctx, 7*24*time.Hour, nil)
	if err != nil || !slices.Equal(got, []string{"DEV-5"}) {
		t.Fatalf("Reclaim = %v, %v; want [DEV-5]", got, err)
	}
	if count(d.commands(), "afm3-dev-5 down --volumes --remove-orphans") != 1 {
		t.Errorf("the earlier run's stack was not removed: %v", d.commands())
	}
	if exists(earlier.composeFile("afm3-dev-5")) || exists(sb.Dir) {
		t.Error("the earlier run's compose file or worktree is still there")
	}
	if got, _ := m.Reclaimable(ctx, 7*24*time.Hour, nil); len(got) != 0 {
		t.Errorf("Reclaimable after Reclaim = %v, want nothing left", got)
	}
}

func TestForwarderSkipsAnIPv6PortAlreadyTaken(t *testing.T) {
	ctx := context.Background()
	if !hasIPv6(ctx) {
		t.Skip("no IPv6 loopback")
	}
	port := echoServer(t)
	var lc net.ListenConfig
	taken, err := lc.Listen(ctx, "tcp6", fmt.Sprintf("[::1]:%d", port))
	if err != nil {
		t.Skipf("cannot take [::1]:%d: %v", port, err)
	}
	t.Cleanup(func() { _ = taken.Close() })

	f := newFixture(t)
	d := &fakeDocker{config: sampleConfig, ps: func(string) string {
		return fmt.Sprintf(`{"Service":"db","Publishers":[{"URL":"127.0.0.1","TargetPort":5432,"PublishedPort":%d,"Protocol":"tcp"}]}`, port)
	}}
	var logs strings.Builder
	m, err := New(Config{Repo: f.operator, Root: f.root, Base: "main", Remote: "origin", Run: "afm17", Stack: &Stack{}, Docker: d,
		Log: slog.New(slog.NewTextHandler(&logs, nil))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	sb, err := m.Create(ctx, "DEV-13", "taken")
	if err != nil {
		t.Fatalf("Create: %v, want the sandbox started on IPv4", err)
	}
	if got := echo(t, "tcp4", sb.Services[0].Host); got != "ping" {
		t.Errorf("tcp4 echoed %q, want ping", got)
	}
	if !strings.Contains(logs.String(), strconv.Itoa(port)) {
		t.Errorf("log does not name the skipped port %d: %q", port, logs.String())
	}
}
