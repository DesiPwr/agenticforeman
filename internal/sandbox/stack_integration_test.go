//go:build integration

package sandbox

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// sampleStack is a database with a fixed host port and container name, the
// shape that breaks when two copies run at once. Setup makes a table and
// writes one row: on a shared database the second setup would fail.
const sampleStack = `services:
  db:
    image: postgres:16-alpine
    container_name: sample-db
    environment:
      POSTGRES_HOST_AUTH_METHOD: trust
    ports:
      - "5432:5432"
    volumes:
      - data:/var/lib/postgresql/data
    healthcheck:
      test: ["CMD", "pg_isready", "-U", "postgres"]
      interval: 1s
      retries: 30
volumes:
  data:
`

func requireDocker(t *testing.T) {
	t.Helper()
	if err := exec.CommandContext(t.Context(), "docker", "info").Run(); err != nil {
		t.Skipf("docker is not available: %v", err)
	}
}

func dockerManager(t *testing.T, f fixture) *Manager {
	t.Helper()
	writeFile(t, f.operator, "compose.yaml", sampleStack)
	git(t, f.operator, "add", "compose.yaml")
	git(t, f.operator, "commit", "-q", "-m", "sample stack")
	git(t, f.operator, "push", "-q", "origin", "main")
	m, err := New(Config{
		Repo: f.operator, Root: f.root, Base: "main", Remote: "origin",
		Run: "afmit" + strings.ToLower(time.Now().Format("150405")),
		Stack: &Stack{
			SetupService: "db",
			Setup:        []string{"psql", "-v", "ON_ERROR_STOP=1", "-h", "db", "-U", "postgres", "-c", "create table t (k text); insert into t values ('x')"},
			WaitTimeout:  2 * time.Minute,
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(m.Close)
	return m
}

func TestThreeStacksRunAtOnceWithTheirOwnDatabases(t *testing.T) {
	requireDocker(t)
	ctx := context.Background()
	f := newFixture(t)
	m := dockerManager(t, f)

	boxes := createAll(ctx, t, m, "DEV-1", "DEV-2", "DEV-3")
	t.Cleanup(func() {
		for _, sb := range boxes {
			_ = m.Ready(context.Background(), sb)
		}
	})

	hosts := map[string]bool{}
	for _, sb := range boxes {
		if len(sb.Services) != 1 || sb.Services[0].Service != "db" || sb.Services[0].Port != 5432 {
			t.Fatalf("%s services = %v, want db 5432", sb.Key, sb.Services)
		}
		if sb.Services[0].Host == "localhost:5432" {
			t.Errorf("%s kept the fixed host port", sb.Key)
		}
		hosts[sb.Services[0].Host] = true
		out, err := m.compose(ctx, sb, "exec", "-T", "db", "psql", "-U", "postgres", "-tAc", "select count(*) from t")
		if err != nil {
			t.Fatalf("%s query: %v", sb.Key, err)
		}
		if strings.TrimSpace(out) != "1" {
			t.Errorf("%s has %s rows, want its own one", sb.Key, out)
		}
	}
	if len(hosts) != 3 {
		t.Errorf("sandboxes share ports: %v", hosts)
	}
}

func TestSetupCannotReachAnotherProjectsDatabase(t *testing.T) {
	requireDocker(t)
	ctx := context.Background()
	f := newFixture(t)
	m := dockerManager(t, f)
	boxes := createAll(ctx, t, m, "DEV-4", "DEV-5")
	t.Cleanup(func() {
		for _, sb := range boxes {
			_ = m.Ready(context.Background(), sb)
		}
	})
	mine, other := boxes[0], boxes[1]
	_, port, _ := strings.Cut(other.Services[0].Host, ":")

	setup := func(args ...string) error {
		full := append([]string{"--profile", setupService, "run", "--rm", "--no-deps", "-T", setupService}, args...)
		_, err := m.compose(ctx, mine, full...)
		return err
	}
	// The control: setup reaches its own database.
	if err := setup("pg_isready", "-h", "db", "-t", "10"); err != nil {
		t.Fatalf("setup cannot reach its own database: %v", err)
	}
	for _, host := range []string{other.Project + "-db-1", "host.docker.internal", "172.17.0.1"} {
		if err := setup("pg_isready", "-h", host, "-p", port, "-t", "3"); err == nil {
			t.Errorf("setup reached %s:%s, outside its project", host, port)
		}
		if err := setup("pg_isready", "-h", host, "-p", "5432", "-t", "3"); err == nil {
			t.Errorf("setup reached %s:5432, outside its project", host)
		}
	}
}

func TestReadyAndFailRemoveTheStackWithItsVolumes(t *testing.T) {
	requireDocker(t)
	ctx := context.Background()
	f := newFixture(t)
	m := dockerManager(t, f)
	boxes := createAll(ctx, t, m, "DEV-6", "DEV-7")
	ready, stalled := boxes[0], boxes[1]
	t.Cleanup(func() { _ = m.Ready(context.Background(), stalled) })

	if err := m.Ready(ctx, ready); err != nil {
		t.Fatalf("Ready: %v", err)
	}
	if got := dockerOut(t, "ps", "-aq", "--filter", "label=com.docker.compose.project="+ready.Project); got != "" {
		t.Errorf("ready ticket's containers remain: %s", got)
	}
	if got := dockerOut(t, "volume", "ls", "-q", "--filter", "label=com.docker.compose.project="+ready.Project); got != "" {
		t.Errorf("ready ticket's volumes remain: %s", got)
	}
	if exists(ready.Dir) {
		t.Error("ready ticket's worktree remains")
	}

	if _, err := m.Fail(ctx, stalled); err != nil {
		t.Fatalf("Fail: %v", err)
	}
	if got := dockerOut(t, "ps", "-q", "--filter", "label=com.docker.compose.project="+stalled.Project); got != "" {
		t.Errorf("stalled ticket's containers still running: %s", got)
	}
	if got := dockerOut(t, "volume", "ls", "-q", "--filter", "label=com.docker.compose.project="+stalled.Project); got != "" {
		t.Errorf("stalled ticket's volumes remain: %s", got)
	}
	if !exists(stalled.Dir) {
		t.Error("stalled ticket's worktree removed")
	}
}

func dockerOut(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "docker", args...).Output()
	if err != nil {
		t.Fatalf("docker %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}
