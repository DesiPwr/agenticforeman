package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeDocker stands in for the docker CLI. It answers compose config and ps
// with canned output and records every other command.
type fakeDocker struct {
	mu        sync.Mutex
	calls     []string
	config    string
	ps        func(project string) string
	upFails   int
	setupFail bool
	// An in-stack check prints checkOut and fails with checkErr, or with
	// checkBlock waits until it is cancelled.
	checkOut   string
	checkErr   error
	checkBlock bool
	// configArgs and configEnv are the last compose config call's arguments
	// and the variables it added to docker's environment.
	configArgs []string
	configEnv  []string
	configErr  error
	env        []string
	logs       string // what compose logs prints
	// imageID is what docker image inspect prints for any image; empty
	// prints nothing, as for a docker that cannot say.
	imageID string
	// images are IDs by image name, ahead of imageID; gone images fail
	// inspect as docker does for an image not on the host. tags are the
	// tags docker image tag made, each with the image it names.
	images map[string]string
	gone   map[string]bool
	tags   map[string]string
}

// image answers the docker image commands: inspect, tag, ls and rm.
func (f *fakeDocker) image(args []string) (string, error) {
	ref := args[len(args)-1]
	switch args[1] {
	case "inspect":
		return f.inspect(ref)
	case "tag":
		if f.tags == nil {
			f.tags = map[string]string{}
		}
		f.tags[ref] = args[2]
	case "ls":
		var refs []string
		for t := range f.tags {
			if strings.HasPrefix(t, ref+":") {
				refs = append(refs, t)
			}
		}
		slices.Sort(refs)
		return strings.Join(refs, "\n"), nil
	case "rm":
		delete(f.tags, ref)
	}
	return "", nil
}

// inspect prints the ID of ref, a gone image failing as docker does.
func (f *fakeDocker) inspect(ref string) (string, error) {
	if f.gone[ref] {
		return "", fmt.Errorf("docker image inspect: exit status 1: Error response from daemon: No such image: %s", ref)
	}
	if id, ok := f.images[ref]; ok {
		return id + "\n", nil
	}
	if id, ok := f.tags[ref]; ok {
		return id + "\n", nil
	}
	if f.imageID != "" {
		return f.imageID + "\n", nil
	}
	return "", nil
}

func (f *fakeDocker) RunEnv(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	f.mu.Lock()
	f.env = env
	f.mu.Unlock()
	return f.Run(ctx, dir, args...)
}

func (f *fakeDocker) Run(ctx context.Context, _ string, args ...string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	env := f.env
	f.env = nil
	if len(args) == 0 || args[0] != "compose" {
		f.calls = append(f.calls, "docker "+strings.Join(args, " "))
		if len(args) > 2 && args[0] == "image" {
			return f.image(args)
		}
		return "", nil
	}
	project, sub := composeCall(args)
	f.calls = append(f.calls, project+" "+strings.Join(sub, " "))
	if len(sub) > 0 && sub[0] == "config" {
		f.configArgs, f.configEnv = slices.Clone(args), env
	}
	switch {
	case slices.Contains(sub, checkService) && f.checkBlock:
		f.mu.Unlock()
		<-ctx.Done()
		f.mu.Lock()
		return "", fmt.Errorf("check cancelled: %w", ctx.Err())
	case slices.Contains(sub, checkService):
		return f.checkOut, f.checkErr
	case len(sub) == 0:
		return "", errors.New("no subcommand")
	case sub[0] == "config":
		return f.config, f.configErr
	case sub[0] == "up" && f.upFails > 0:
		f.upFails--
		return "", errors.New("container db is unhealthy")
	case slices.Contains(sub, "run") && f.setupFail:
		return "", errors.New("setup failed")
	case sub[0] == "logs":
		return f.logs, nil
	case sub[0] == "ps" && f.ps != nil:
		return f.ps(project), nil
	}
	return "", nil
}

// composeCall splits "compose -p P [-f F]... [--project-directory D] sub..."
// into the project and the subcommand.
func composeCall(args []string) (string, []string) {
	var project string
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "-p":
			project = args[i+1]
			i++
		case "-f", "--project-directory":
			i++
		default:
			return project, args[i:]
		}
	}
	return project, nil
}

func (f *fakeDocker) commands() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

const sampleConfig = `{
  "name": "afm17-dev-1",
  "services": {
    "db": {
      "image": "postgres:16-alpine",
      "container_name": "shared-db",
      "ports": [{"mode": "ingress", "target": 5432, "published": "5432", "protocol": "tcp"}],
      "networks": {"default": null},
      "healthcheck": {"test": ["CMD", "pg_isready"]}
    },
    "app": {
      "build": {"context": "/wt/dev-1"},
      "depends_on": {"db": {"condition": "service_healthy", "required": true}},
      "ports": [{"mode": "ingress", "target": 8080, "published": "8080", "protocol": "tcp"}],
      "extra_hosts": ["host.docker.internal:host-gateway"],
      "environment": {"DATABASE_URL": "postgres://db:5432/app"}
    }
  },
  "networks": {"default": {"name": "afm17-dev-1_default"}},
  "volumes": {"data": {"name": "afm17-dev-1_data"}}
}`

func decode(t *testing.T, s string) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func service(t *testing.T, cfg map[string]any, name string) map[string]any {
	t.Helper()
	svc, ok := cfg["services"].(map[string]any)[name].(map[string]any)
	if !ok {
		t.Fatalf("no service %s in %v", name, cfg["services"])
	}
	return svc
}

func TestIsolatePublishesEphemeralLoopbackPorts(t *testing.T) {
	cfg, err := isolate(decode(t, sampleConfig), "afm17-dev-1", "app")
	if err != nil {
		t.Fatalf("isolate: %v", err)
	}
	for _, name := range []string{"db", "app"} {
		assertIsolated(t, name, service(t, cfg, name))
	}
	setupNet := cfg["networks"].(map[string]any)[setupNetwork].(map[string]any)
	if setupNet["internal"] != true || setupNet["name"] != "afm17-dev-1_"+setupNetwork {
		t.Errorf("setup network = %v, want internal and named for the project", setupNet)
	}
}

func assertIsolated(t *testing.T, name string, svc map[string]any) {
	t.Helper()
	for _, p := range svc["ports"].([]any) {
		port := p.(map[string]any)
		if port["host_ip"] != "127.0.0.1" {
			t.Errorf("%s port %v binds %v, want 127.0.0.1", name, port["target"], port["host_ip"])
		}
		if _, ok := port["published"]; ok {
			t.Errorf("%s port %v keeps a fixed host port %v", name, port["target"], port["published"])
		}
	}
	if _, ok := svc["container_name"]; ok {
		t.Errorf("%s keeps a fixed container name, which collides across projects", name)
	}
	nets := svc["networks"].(map[string]any)
	if _, ok := nets["default"]; !ok {
		t.Errorf("%s left the default network: %v", name, nets)
	}
	if _, ok := nets[setupNetwork]; !ok {
		t.Errorf("%s is not on the setup network: %v", name, nets)
	}
}

func TestIsolateSetupServiceOnlyReachesItsProject(t *testing.T) {
	cfg, err := isolate(decode(t, sampleConfig), "afm17-dev-1", "app")
	if err != nil {
		t.Fatalf("isolate: %v", err)
	}
	setup := service(t, cfg, setupService)
	if got := setup["networks"]; !reflect.DeepEqual(got, map[string]any{setupNetwork: nil}) {
		t.Errorf("setup networks = %v, want only the internal setup network", got)
	}
	for _, key := range []string{"ports", "depends_on", "extra_hosts", "container_name"} {
		if _, ok := setup[key]; ok {
			t.Errorf("setup keeps %s", key)
		}
	}
	if got := setup["profiles"]; !reflect.DeepEqual(got, []any{setupService}) {
		t.Errorf("setup profiles = %v, want it kept out of up", got)
	}
	if setup["build"] == nil || setup["environment"] == nil {
		t.Errorf("setup lost the app's build or environment: %v", setup)
	}
	if _, ok := service(t, cfg, "app")["extra_hosts"]; !ok {
		t.Error("isolate changed the app service itself")
	}
}

func TestIsolateRefuses(t *testing.T) {
	tests := []struct {
		name, config, setup string
	}{
		{name: "host network", config: `{"services":{"db":{"image":"x","network_mode":"host"}}}`},
		{name: "another container's network", config: `{"services":{"db":{"image":"x","network_mode":"container:other"}}}`},
		{name: "external network", config: `{"services":{"db":{"image":"x"}},"networks":{"shared":{"external":true}}}`},
		{name: "external volume", config: `{"services":{"db":{"image":"x"}},"volumes":{"pg":{"external":true}}}`},
		{name: "unknown setup service", config: `{"services":{"db":{"image":"x"}}}`, setup: "app"},
		{name: "name taken", config: `{"services":{"afm-setup":{"image":"x"}}}`},
		{name: "no services", config: `{}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := isolate(decode(t, tt.config), "p", tt.setup); err == nil {
				t.Error("isolate succeeded, want an error")
			}
		})
	}
}

func TestIsolateAllowsAServiceNetwork(t *testing.T) {
	cfg := `{"services":{"db":{"image":"x"},"side":{"image":"y","network_mode":"service:db"}}}`
	out, err := isolate(decode(t, cfg), "p", "")
	if err != nil {
		t.Fatalf("isolate: %v", err)
	}
	if _, ok := service(t, out, "side")["networks"]; ok {
		t.Error("a service sharing another's network must not get networks of its own")
	}
	if _, ok := out["services"].(map[string]any)[setupService]; ok {
		t.Error("no setup service was asked for, but one was added")
	}
}

func TestParsePS(t *testing.T) {
	want := []Endpoint{
		{Service: "app", Port: 8080, Host: "localhost:55002"},
		{Service: "db", Port: 5432, Host: "localhost:55001"},
	}
	lines := `{"Service":"db","Publishers":[{"URL":"127.0.0.1","TargetPort":5432,"PublishedPort":55001,"Protocol":"tcp"}]}
{"Service":"app","Publishers":[{"URL":"127.0.0.1","TargetPort":8080,"PublishedPort":55002,"Protocol":"tcp"},{"URL":"","TargetPort":9000,"PublishedPort":0,"Protocol":"tcp"}]}`
	array := "[" + strings.ReplaceAll(lines, "\n", ",") + "]"
	for name, out := range map[string]string{"one object per line": lines, "array": array, "empty": ""} {
		t.Run(name, func(t *testing.T) {
			got, err := parsePS(out)
			if err != nil {
				t.Fatalf("parsePS: %v", err)
			}
			if name == "empty" {
				if len(got) != 0 {
					t.Errorf("got %v, want none", got)
				}
				return
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("got %v, want %v", got, want)
			}
		})
	}
	if _, err := parsePS("not json"); err == nil {
		t.Error("parsePS of junk succeeded")
	}
}

func TestProjectName(t *testing.T) {
	tests := []struct{ run, key, want string }{
		{run: "afm17", key: "DEV-13", want: "afm17-dev-13"},
		{run: "My Run.2", key: "DEV-1", want: "my-run-2-dev-1"},
		{run: "-x", key: "DEV-1", want: "x-dev-1"},
	}
	for _, tt := range tests {
		if got := projectName(tt.run, tt.key); got != tt.want {
			t.Errorf("projectName(%q, %q) = %q, want %q", tt.run, tt.key, got, tt.want)
		}
	}
}

// stackFixture is a git fixture whose manager runs a stack on fakeDocker.
func (f fixture) stackManager(t *testing.T, d *fakeDocker, stack Stack) *Manager {
	t.Helper()
	m, err := New(Config{Repo: f.operator, Root: f.root, Base: "main", Remote: "origin", Run: "afm17", Stack: &stack, Docker: d})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	m.now = func() time.Time { return time.Unix(1795000000, 0) }
	t.Cleanup(m.Close)
	return m
}

func TestNewRefusesAStackWithoutARun(t *testing.T) {
	f := newFixture(t)
	if _, err := New(Config{Repo: f.operator, Root: f.root, Base: "main", Remote: "origin", Stack: &Stack{}}); err == nil {
		t.Error("New with a stack and no run succeeded, want an error")
	}
}

func TestCreateStartsTheTicketsOwnProject(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	d := &fakeDocker{config: sampleConfig, ps: func(string) string {
		return `{"Service":"db","Publishers":[{"URL":"127.0.0.1","TargetPort":5432,"PublishedPort":0,"Protocol":"tcp"}]}`
	}}
	m := f.stackManager(t, d, Stack{Files: []string{"compose.yaml"}, SetupService: "app", Setup: []string{"make", "migrate"}})

	sb, err := m.Create(ctx, "DEV-1", "first")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if sb.Project != "afm17-dev-1" {
		t.Errorf("project = %q, want afm17-dev-1", sb.Project)
	}
	want := []string{
		"afm17-dev-1 config --format json",
		"afm17-dev-1 up --detach --wait --wait-timeout 300",
		"afm17-dev-1 --profile afm-setup run --rm --no-deps -T afm-setup make migrate",
		"afm17-dev-1 ps --format json",
	}
	if got := d.commands(); !slices.Equal(got, want) {
		t.Errorf("docker calls:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	gen, err := os.ReadFile(m.composeFile(sb.Project))
	if err != nil {
		t.Fatalf("generated compose file: %v", err)
	}
	if strings.HasPrefix(m.composeFile(sb.Project), sb.Dir) {
		t.Error("generated compose file is inside the worktree, where the builder would commit it")
	}
	if !strings.Contains(string(gen), `"internal":true`) {
		t.Errorf("generated file has no internal setup network: %s", gen)
	}
}

// A pack's recipe names its Compose files by absolute path, outside the
// worktree; they still build and mount the ticket's worktree, through
// AFM_WORKTREE and the project directory.
func TestCreateReadsComposeFilesFromThePack(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	d := &fakeDocker{config: sampleConfig}
	packFile := filepath.Join(t.TempDir(), "stacks", "web", "compose.yaml")
	m := f.stackManager(t, d, Stack{Files: []string{packFile, "compose.override.yaml"}})

	sb, err := m.Create(ctx, "DEV-1", "first")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	args := strings.Join(d.configArgs, " ")
	for _, want := range []string{"-f " + packFile + " ", "-f " + filepath.Join(sb.Dir, "compose.override.yaml") + " ",
		"--project-directory " + sb.Dir + " "} {
		if !strings.Contains(args, want) {
			t.Errorf("compose config args %q lack %q", args, want)
		}
	}
	if want := "AFM_WORKTREE=" + sb.Dir; !slices.Contains(d.configEnv, want) {
		t.Errorf("compose config environment = %q, want %s", d.configEnv, want)
	}
}

func TestCreateRetriesAFailedHealthCheckOnce(t *testing.T) {
	tests := []struct {
		name      string
		upFails   int
		setupFail bool
		wantErr   bool
		wantDowns int
		wantUps   int
	}{
		{name: "healthy", wantUps: 1},
		{name: "unhealthy once", upFails: 1, wantUps: 2, wantDowns: 1},
		{name: "unhealthy twice", upFails: 2, wantUps: 2, wantDowns: 1, wantErr: true},
		{name: "setup fails", setupFail: true, wantUps: 2, wantDowns: 1, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			d := &fakeDocker{config: sampleConfig, upFails: tt.upFails, setupFail: tt.setupFail}
			m := f.stackManager(t, d, Stack{SetupService: "app", Setup: []string{"migrate"}})
			_, err := m.Create(context.Background(), "DEV-2", "x")
			if (err != nil) != tt.wantErr {
				t.Fatalf("Create error = %v, want error %v", err, tt.wantErr)
			}
			ups, downs := count(d.commands(), "afm17-dev-2 up "), count(d.commands(), "afm17-dev-2 down --volumes --remove-orphans")
			if ups != tt.wantUps || downs != tt.wantDowns {
				t.Errorf("up %d times, down %d times; want %d and %d:\n%s", ups, downs, tt.wantUps, tt.wantDowns, strings.Join(d.commands(), "\n"))
			}
		})
	}
}

func count(calls []string, prefix string) int {
	n := 0
	for _, c := range calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

// A stalled or held ticket keeps its worktree and work, but not its stack:
// a held ticket's volumes could hold tens of GB for as long as it waits.
func TestFailRemovesTheStackWithItsVolumes(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	d := &fakeDocker{config: sampleConfig}
	m := f.stackManager(t, d, Stack{})
	sb, err := m.Create(ctx, "DEV-3", "stalls")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	ref, err := m.Fail(ctx, sb)
	if err != nil {
		t.Fatalf("Fail: %v", err)
	}
	if ref == "" || !exists(sb.Dir) {
		t.Errorf("Fail gave ref %q, worktree kept %v; want both", ref, exists(sb.Dir))
	}
	if calls := d.commands(); !slices.Contains(calls, "afm17-dev-3 down --volumes --remove-orphans") {
		t.Errorf("docker calls = %q, want the project removed with its volumes", calls)
	}
	if exists(m.composeFile(m.project("DEV-3"))) {
		t.Error("generated compose file kept")
	}
}

func TestReadyTearsDownStackAndWorktreeAndKeepsBranch(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	d := &fakeDocker{config: sampleConfig}
	m := f.stackManager(t, d, Stack{})
	sb := committedSandbox(t, m, "DEV-4")

	if err := m.Ready(ctx, sb); err != nil {
		t.Fatalf("Ready: %v", err)
	}
	if count(d.commands(), "afm17-dev-4 down --volumes --remove-orphans") != 1 {
		t.Errorf("project not removed with its volumes:\n%s", strings.Join(d.commands(), "\n"))
	}
	if exists(sb.Dir) {
		t.Error("worktree kept, want it removed")
	}
	if exists(m.composeFile(sb.Project)) {
		t.Error("generated compose file kept")
	}
	if git(t, f.operator, "branch", "--list", sb.Branch) == "" {
		t.Error("branch deleted, want it kept until the merge")
	}

	// The merge comes later and still retires the branch.
	if err := m.Merged(ctx, sb); err != nil {
		t.Fatalf("Merged after Ready: %v", err)
	}
	if git(t, f.operator, "branch", "--list", sb.Branch) != "" {
		t.Error("branch kept after the merge")
	}
	if count(d.commands(), "afm17-dev-4 down") != 1 {
		t.Error("Merged ran down again on a project Ready already removed")
	}
}

func TestReadyWithoutAStackRemovesTheWorktree(t *testing.T) {
	f := newFixture(t)
	m := f.manager(t)
	sb := committedSandbox(t, m, "DEV-5")
	if err := m.Ready(context.Background(), sb); err != nil {
		t.Fatalf("Ready: %v", err)
	}
	if exists(sb.Dir) {
		t.Error("worktree kept")
	}
}

func TestMergedRemovesAStackStillUp(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	d := &fakeDocker{config: sampleConfig}
	m := f.stackManager(t, d, Stack{})
	sb := committedSandbox(t, m, "DEV-6")
	if err := m.Merged(ctx, sb); err != nil {
		t.Fatalf("Merged: %v", err)
	}
	if count(d.commands(), "afm17-dev-6 down --volumes --remove-orphans") != 1 {
		t.Errorf("project not removed:\n%s", strings.Join(d.commands(), "\n"))
	}
}

// checkDryRun checks Reclaimable names only due, which Reclaim would remove
// next, and removes nothing of it.
func checkDryRun(t *testing.T, m *Manager, d *fakeDocker, due Sandbox, keep time.Duration, building map[string]bool) {
	t.Helper()
	before := len(d.commands())
	dry, err := m.Reclaimable(context.Background(), keep, building)
	if err != nil || !slices.Equal(dry, []string{due.Key}) {
		t.Fatalf("Reclaimable = %v, %v; want [%s]", dry, err, due.Key)
	}
	if !exists(due.Dir) || len(d.commands()) != before {
		t.Fatalf("Reclaimable removed %s's leftovers", due.Key)
	}
}

func TestReclaimRemovesStalledSandboxesPastTheirKeep(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	d := &fakeDocker{config: sampleConfig}
	m := f.stackManager(t, d, Stack{})
	day := 24 * time.Hour
	start := time.Unix(1795000000, 0)

	stall := func(key string, at time.Time) Sandbox {
		sb := committedSandbox(t, m, key)
		m.now = func() time.Time { return at }
		if _, err := m.Fail(ctx, sb); err != nil {
			t.Fatalf("Fail %s: %v", key, err)
		}
		return sb
	}
	old := stall("DEV-7", start)
	recent := stall("DEV-8", start.Add(5*day))
	building := stall("DEV-9", start)
	// DEV-10 stalled long ago, then stalled again recently: its newest ref counts.
	again := stall("DEV-10", start)
	m.now = func() time.Time { return start.Add(6 * day) }
	if _, err := m.Fail(ctx, again); err != nil {
		t.Fatal(err)
	}

	m.now = func() time.Time { return start.Add(8 * day) }
	checkDryRun(t, m, d, old, 7*day, map[string]bool{"DEV-9": true})
	got, err := m.Reclaim(ctx, 7*day, map[string]bool{"DEV-9": true})
	if err != nil {
		t.Fatalf("Reclaim: %v", err)
	}
	if !slices.Equal(got, []string{"DEV-7"}) {
		t.Errorf("reclaimed %v, want [DEV-7]", got)
	}
	if exists(old.Dir) {
		t.Error("DEV-7's worktree kept past its keep period")
	}
	if git(t, f.operator, "for-each-ref", "refs/afm/recovery/dev-7") == "" {
		t.Error("DEV-7's recovery ref deleted, want it kept")
	}
	if git(t, f.operator, "branch", "--list", old.Branch) == "" {
		t.Error("DEV-7's branch deleted, want it kept")
	}
	if count(d.commands(), "afm17-dev-7 down --volumes --remove-orphans") != 1 {
		t.Error("DEV-7's volumes not removed")
	}
	for _, sb := range []Sandbox{recent, building, again} {
		if !exists(sb.Dir) {
			t.Errorf("%s's worktree removed, want it kept", sb.Key)
		}
	}

	// Running it again finds nothing more to do.
	if got, err := m.Reclaim(ctx, 7*day, nil); err != nil || len(got) != 1 || got[0] != "DEV-9" {
		t.Errorf("second Reclaim = %v, %v; want only DEV-9, now not building", got, err)
	}
}

// echoServer stands in for a container's published port on 127.0.0.1.
func echoServer(t *testing.T) int {
	t.Helper()
	var lc net.ListenConfig
	backend, err := lc.Listen(t.Context(), "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = backend.Close() })
	go func() {
		for {
			c, err := backend.Accept()
			if err != nil {
				return
			}
			go func() { defer func() { _ = c.Close() }(); _, _ = io.Copy(c, c) }()
		}
	}()
	return backend.Addr().(*net.TCPAddr).Port
}

func TestForwarderAnswersOnIPv6(t *testing.T) {
	ctx := context.Background()
	if !hasIPv6(ctx) {
		t.Skip("no IPv6 loopback")
	}
	port := echoServer(t)
	f := newFixture(t)
	d := &fakeDocker{config: sampleConfig, ps: func(string) string {
		return fmt.Sprintf(`{"Service":"db","Publishers":[{"URL":"127.0.0.1","TargetPort":5432,"PublishedPort":%d,"Protocol":"tcp"}]}`, port)
	}}
	m := f.stackManager(t, d, Stack{})
	sb, err := m.Create(ctx, "DEV-11", "ipv6")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	wantHost := fmt.Sprintf("localhost:%d", port)
	if len(sb.Services) != 1 || sb.Services[0].Host != wantHost {
		t.Fatalf("services = %v, want db at %s", sb.Services, wantHost)
	}
	for _, network := range []string{"tcp4", "tcp6"} {
		if got := echo(t, network, sb.Services[0].Host); got != "ping" {
			t.Errorf("%s %s echoed %q, want ping", network, sb.Services[0].Host, got)
		}
	}

	if _, err := m.Fail(ctx, sb); err != nil {
		t.Fatal(err)
	}
	d6 := net.Dialer{Timeout: time.Second}
	if c, err := d6.DialContext(ctx, "tcp6", fmt.Sprintf("[::1]:%d", port)); err == nil {
		_ = c.Close()
		t.Error("IPv6 forwarder still listening after Fail")
	}
}

func echo(t *testing.T, network, host string) string {
	t.Helper()
	_, port, _ := net.SplitHostPort(host)
	addr := map[string]string{"tcp4": "127.0.0.1", "tcp6": "::1"}[network]
	d := net.Dialer{Timeout: 2 * time.Second}
	c, err := d.DialContext(t.Context(), network, net.JoinHostPort(addr, port))
	if err != nil {
		t.Fatalf("dial %s: %v", network, err)
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(c, buf); err != nil {
		t.Fatalf("read over %s: %v", network, err)
	}
	return string(buf)
}

func TestComposeFileLivesUnderTheRoot(t *testing.T) {
	f := newFixture(t)
	m := f.stackManager(t, &fakeDocker{config: sampleConfig}, Stack{})
	if got := m.composeFile("afm17-dev-1"); filepath.Dir(filepath.Dir(got)) != m.cfg.Root {
		t.Errorf("compose file %s is not under %s", got, m.cfg.Root)
	}
}
