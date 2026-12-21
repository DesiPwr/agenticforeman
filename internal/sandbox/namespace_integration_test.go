//go:build integration

package sandbox

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// twoServiceStack is a shape seen in practice: tests dial a database
// and an API at fixed localhost ports, the API is built from the repo, and
// the API's config names the database by service.
const twoServiceStack = `services:
  postgres:
    image: postgres:16-alpine
    container_name: dev-postgres
    environment:
      POSTGRES_HOST_AUTH_METHOD: trust
    ports:
      - "5432:5432"
    healthcheck:
      test: ["CMD", "pg_isready", "-U", "postgres"]
      interval: 1s
      retries: 30
  api:
    build: ./api
    environment:
      DB_HOST: postgres
    ports:
      - "9093:9093"
`

const apiDockerfile = `FROM busybox:1.36
RUN mkdir /www && echo api-from-branch > /www/index.html
CMD ["httpd", "-f", "-p", "9093", "-h", "/www"]
`

func namespaceManager(t *testing.T, f fixture) *Manager {
	t.Helper()
	writeFile(t, f.operator, "compose.yaml", twoServiceStack)
	if err := os.MkdirAll(filepath.Join(f.operator, "api"), 0o750); err != nil {
		t.Fatal(err)
	}
	writeFile(t, f.operator, "api/Dockerfile", apiDockerfile)
	git(t, f.operator, "add", ".")
	git(t, f.operator, "commit", "-q", "-m", "two-service stack")
	git(t, f.operator, "push", "-q", "origin", "main")
	m, err := New(Config{
		Repo: f.operator, Root: f.root, Base: "main", Remote: "origin",
		Run: "afmns" + strings.ToLower(time.Now().Format("150405")),
		Stack: &Stack{
			SetupService: "postgres",
			Setup:        []string{"psql", "-v", "ON_ERROR_STOP=1", "-h", "localhost", "-U", "postgres", "-c", "create table t (k text); insert into t values ('setup')"},
			WaitTimeout:  2 * time.Minute,
			Runner:       &Runner{Image: "postgres:16-alpine"},
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(m.Close)
	return m
}

// devStack stands in for the operator's own dev database on this machine,
// on a host port, with a table no ticket's database has.
func devStack(t *testing.T) string {
	t.Helper()
	name := "afm-dev-" + strings.ToLower(time.Now().Format("150405.000"))
	name = strings.ReplaceAll(name, ".", "")
	dockerOut(t, "run", "-d", "--name", name, "-e", "POSTGRES_HOST_AUTH_METHOD=trust", "-p", "127.0.0.1::5432", "postgres:16-alpine")
	t.Cleanup(func() { _ = runDocker("rm", "-f", "-v", name) })
	for range 60 {
		if runDocker("exec", name, "psql", "-U", "postgres", "-c", "create table dev_only (k text)") == nil {
			break
		}
		// Polls until the database takes the table; a slow start only
		// means more polls, so it cannot race.
		time.Sleep(time.Second)
	}
	_, port, _ := strings.Cut(dockerOut(t, "port", name, "5432/tcp"), ":")
	return strings.TrimSpace(strings.Split(port, "\n")[0])
}

func runDocker(args ...string) error {
	_, err := execDocker{}.Run(context.Background(), ".", args...)
	return err
}

func TestTwoStacksAnswerOnLocalhostSideBySideAndNeverReachTheDevStack(t *testing.T) {
	requireDocker(t)
	ctx := context.Background()
	devPort := devStack(t)
	f := newFixture(t)
	m := namespaceManager(t, f)
	boxes := createAll(ctx, t, m, "DEV-1", "DEV-2")
	t.Cleanup(func() {
		for _, sb := range boxes {
			_ = m.Ready(context.Background(), sb)
		}
	})

	for _, sb := range boxes {
		assertNothingPublished(ctx, t, m, sb)
		assertServicesOnLocalhost(ctx, t, m, sb)
		// Its own database: setup's row and its own, never the other ticket's.
		if rc := inStack(ctx, t, m, sb, "psql -h localhost -U postgres -v ON_ERROR_STOP=1 -c \"insert into t values ('"+sb.Key+"')\""); !rc.Passed {
			t.Fatalf("%s insert: %s", sb.Key, rc.Output)
		}
	}
	for _, sb := range boxes {
		rc := inStack(ctx, t, m, sb, "psql -h localhost -U postgres -tAc 'select count(*) from t'")
		if !rc.Passed || strings.TrimSpace(rc.Output) != "2" {
			t.Errorf("%s has %q rows, want setup's and its own: %+v", sb.Key, rc.Output, rc)
		}
		assertNoDevStack(ctx, t, m, sb, devPort)
	}
	// The check's own exit status and output are the result.
	rc := inStack(ctx, t, m, boxes[0], "echo broke; exit 3")
	if rc.Passed || rc.Exit != 3 || !strings.Contains(rc.Output, "broke") {
		b, _ := json.Marshal(rc)
		t.Errorf("failing check = %s, want exit 3 with its output", b)
	}
}

func inStack(ctx context.Context, t *testing.T, m *Manager, sb Sandbox, cmd string) CheckRun {
	t.Helper()
	rc, err := m.StackCheck(ctx, sb.Key, "probe", cmd, "test", 2*time.Minute)
	if err != nil {
		t.Fatalf("%s StackCheck: %v", sb.Key, err)
	}
	return rc
}

func assertNothingPublished(ctx context.Context, t *testing.T, m *Manager, sb Sandbox) {
	t.Helper()
	if len(sb.Services) != 0 {
		t.Errorf("%s publishes %v on the host, want nothing", sb.Key, sb.Services)
	}
	out, err := m.compose(ctx, sb, "ps", "--format", "json")
	if err != nil {
		t.Fatalf("%s ps: %v", sb.Key, err)
	}
	ps, err := decodePS(strings.TrimSpace(out))
	if err != nil || len(ps) == 0 {
		t.Fatalf("%s ps = %v, %v; want its containers", sb.Key, ps, err)
	}
	for _, e := range ps {
		for _, p := range e.Publishers {
			if p.PublishedPort != 0 {
				t.Errorf("%s service %s is published on host port %d", sb.Key, e.Service, p.PublishedPort)
			}
		}
	}
}

// assertServicesOnLocalhost checks each service answers on localhost at its
// own port, and by its service name.
func assertServicesOnLocalhost(ctx context.Context, t *testing.T, m *Manager, sb Sandbox) {
	t.Helper()
	for _, cmd := range []string{
		"pg_isready -h localhost -p 5432 -t 10",
		"pg_isready -h postgres -p 5432 -t 10",
		"wget -qO- http://localhost:9093/ | grep -q api-from-branch",
		"wget -qO- http://api:9093/ | grep -q api-from-branch",
	} {
		if rc := inStack(ctx, t, m, sb, cmd); !rc.Passed {
			t.Errorf("%s: %q failed in the stack: %s", sb.Key, cmd, rc.Output)
		}
	}
}

// assertNoDevStack checks the stack never reaches the operator's dev
// database, by localhost or through the host.
func assertNoDevStack(ctx context.Context, t *testing.T, m *Manager, sb Sandbox, devPort string) {
	t.Helper()
	if rc := inStack(ctx, t, m, sb, "psql -h localhost -U postgres -tAc 'select 1 from dev_only'"); rc.Passed {
		t.Errorf("%s reached the dev database on localhost", sb.Key)
	}
	for _, host := range []string{"host.docker.internal", "172.17.0.1"} {
		if rc := inStack(ctx, t, m, sb, "pg_isready -h "+host+" -p "+devPort+" -t 3"); rc.Passed {
			t.Errorf("%s reached the dev database at %s:%s", sb.Key, host, devPort)
		}
	}
}
