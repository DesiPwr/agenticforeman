package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/resources"
	"github.com/DesiPwr/agenticforeman/internal/servers"
	"github.com/DesiPwr/agenticforeman/internal/setup"
)

// fakeTools writes claude, gh and git commands that exit with the code
// given, so afm's own checks run without the real ones. A tool left out
// succeeds.
func fakeTools(t *testing.T, codes map[string]int) []string {
	t.Helper()
	bin := t.TempDir()
	for _, tool := range []string{"claude", "gh", "git"} {
		body := "#!/bin/sh\nexit " + string(rune('0'+codes[tool])) + "\n"
		if err := os.WriteFile(filepath.Join(bin, tool), []byte(body), 0o700); err != nil { //nolint:gosec // G306: a test's own script
			t.Fatal(err)
		}
	}
	return []string{"PATH=" + bin + ":/usr/bin:/bin"}
}

// setupDepsFor is setup in a fresh home with tools answering as codes and
// a Docker of 16 GiB.
func setupDepsFor(t *testing.T, codes map[string]int) setupDeps {
	t.Helper()
	return setupDeps{
		home:   t.TempDir(),
		getenv: noEnv,
		env:    fakeTools(t, codes),
		docker: func(context.Context) (resources.DockerMemory, error) {
			return resources.DockerMemory{TotalBytes: 16 << 30}, nil
		},
		verify: verify,
	}
}

// writePack writes a file-tracker pack with body appended.
func writePack(t *testing.T, body string) string {
	t.Helper()
	dir := filePack(t, "")
	f, err := os.OpenFile(filepath.Join(dir, pack.FileName), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.WriteString(body); err != nil {
		t.Fatal(err)
	}
	return dir
}

func itemNamed(t *testing.T, r setup.Report, name string) setup.Item {
	t.Helper()
	for _, it := range r.Items {
		if strings.Contains(it.Name, name) {
			return it
		}
	}
	t.Fatalf("no item %q in %+v", name, r.Items)
	return setup.Item{}
}

func TestSetupPackStepsShowDoneOrTheirFix(t *testing.T) {
	t.Parallel()
	dir := writePack(t, "\n[[setup]]\nname = \"Passing\"\ncheck = \"true\"\n"+
		"\n[[setup]]\nname = \"Failing\"\ncheck = \"false\"\nfix = \"make thing\"\ninstructions = \"Make the thing.\"\n")
	r, err := walkSetup(t.Context(), cli.SetupOptions{Pack: dir}, setupDepsFor(t, nil))
	if err != nil {
		t.Fatalf("walkSetup: %v", err)
	}
	if it := itemNamed(t, r, "Passing"); it.State != setup.Done {
		t.Errorf("passing step = %+v, want done", it)
	}
	if it := itemNamed(t, r, "Failing"); it.State != setup.Missing || it.Fix != "Make the thing. Or run: make thing" {
		t.Errorf("failing step = %+v, want missing with its instructions and fix", it)
	}
	if it := itemNamed(t, r, "Tickets"); it.State != setup.Todo || !strings.Contains(it.Fix, "tickets/") {
		t.Errorf("instruction-only step = %+v, want a to-do with its instructions", it)
	}
	if it := itemNamed(t, r, "passes its checks"); it.State != setup.Done {
		t.Errorf("pack checks = %+v, want done", it)
	}
	if r.Pack != dir || r.Missing() != 1 {
		t.Errorf("report pack %q with %d missing, want %q with 1", r.Pack, r.Missing(), dir)
	}
}

// --check changes nothing: no servers.toml, no environment file, and no
// fix run even when the person would agree to it.
func TestSetupCheckChangesNothing(t *testing.T) {
	t.Parallel()
	d := setupDepsFor(t, nil)
	marker := filepath.Join(d.home, "fixed")
	dir := writePack(t, "\n[[setup]]\nname = \"Thing\"\ncheck = \"test -f "+marker+"\"\nfix = \"touch "+marker+"\"\n")
	yes := func(string, string) bool { return true }
	r, err := walkSetup(t.Context(), cli.SetupOptions{Server: "team", Pack: dir, Check: true, Confirm: yes}, d)
	if err != nil {
		t.Fatalf("walkSetup: %v", err)
	}
	for _, path := range []string{servers.Path(d.home), filepath.Join(d.home, ".afm", "team", "env"), marker} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s exists after --check (%v), want nothing written", path, err)
		}
	}
	if it := itemNamed(t, r, "servers.toml"); it.State != setup.Missing || !strings.Contains(it.Fix, "afm setup --server team --pack "+dir) {
		t.Errorf("servers.toml item = %+v, want missing with the command that writes it", it)
	}
	if it := itemNamed(t, r, "Thing"); it.State != setup.Missing {
		t.Errorf("Thing = %+v, want missing", it)
	}
}

func TestSetupWritesTheServerAndRunsAgreedFixes(t *testing.T) {
	t.Parallel()
	d := setupDepsFor(t, nil)
	marker := filepath.Join(d.home, "fixed")
	dir := writePack(t, "\n[[setup]]\nname = \"Thing\"\ncheck = \"test -f "+marker+"\"\nfix = \"touch "+marker+"\"\n")
	yes := func(string, string) bool { return true }
	o := cli.SetupOptions{Server: "team", Pack: dir, Confirm: yes}
	r, err := walkSetup(t.Context(), o, d)
	if err != nil {
		t.Fatalf("walkSetup: %v", err)
	}
	for _, name := range []string{"servers.toml", "Environment file", "Thing"} {
		if it := itemNamed(t, r, name); it.State != setup.Fixed {
			t.Errorf("%s = %+v, want fixed", name, it)
		}
	}
	list, err := servers.Load(servers.Path(d.home), d.home)
	if err != nil {
		t.Fatal(err)
	}
	s, err := list.Find("team")
	if err != nil || s.Pack != dir || s.Addr != "127.0.0.1:7766" || s.EnvFile != filepath.Join(d.home, ".afm", "team", "env") {
		t.Errorf("team = %+v, %v; want it on 7766 with the pack and an environment file", s, err)
	}
	if info, err := os.Stat(s.EnvFile); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("environment file = %v, %v; want it made, mode 600", info, err)
	}
	// Run again, everything is done and nothing is written.
	r, err = walkSetup(t.Context(), o, d)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range r.Items {
		if it.State != setup.Done && it.State != setup.Todo {
			t.Errorf("second setup: %+v, want done", it)
		}
	}
}

func TestSetupPicksAFreeAddressForANewServer(t *testing.T) {
	t.Parallel()
	d := setupDepsFor(t, nil)
	if err := servers.Save(servers.Path(d.home), d.home, servers.Server{Name: "me", Addr: "127.0.0.1:7766"}); err != nil {
		t.Fatal(err)
	}
	if _, err := walkSetup(t.Context(), cli.SetupOptions{Server: "team", Confirm: nil}, d); err != nil {
		t.Fatal(err)
	}
	list, _ := servers.Load(servers.Path(d.home), d.home)
	if s, err := list.Find("team"); err != nil || s.Addr != "127.0.0.1:7767" {
		t.Errorf("team = %+v, %v; want the next free port, 7767", s, err)
	}
}

// Credentials reach the checks from the server's environment file, but no
// value is ever in the report, and a check's output is never kept.
func TestSetupNeverShowsACredential(t *testing.T) {
	t.Parallel()
	d := setupDepsFor(t, nil)
	const secret = "s3cret-value-1234"
	dir := writePack(t, "\n[[setup]]\nname = \"Has token\"\ncheck = \"test \\\"$TEAM_TOKEN\\\" = "+secret+"\"\n"+
		"\n[[setup]]\nname = \"Echoes\"\ncheck = \"echo $TEAM_TOKEN; echo $TEAM_TOKEN >&2; exit 1\"\n")
	if _, err := walkSetup(t.Context(), cli.SetupOptions{Server: "team", Pack: dir}, d); err != nil {
		t.Fatal(err)
	}
	env := filepath.Join(d.home, ".afm", "team", "env")
	if err := os.WriteFile(env, []byte("TEAM_TOKEN="+secret+"\nLINEAR_API_KEY="+secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := walkSetup(t.Context(), cli.SetupOptions{Server: "team", Pack: dir}, d)
	if err != nil {
		t.Fatal(err)
	}
	if it := itemNamed(t, r, "Has token"); it.State != setup.Done {
		t.Errorf("Has token = %+v, want done with the environment file's value", it)
	}
	data, _ := json.Marshal(r)
	if strings.Contains(string(data), secret) {
		t.Errorf("report %s holds the credential", data)
	}
}

func TestSetupAFMsOwnNeedsSayHowToFixThem(t *testing.T) {
	t.Parallel()
	d := setupDepsFor(t, map[string]int{"claude": 1, "gh": 1, "git": 1})
	r, err := walkSetup(t.Context(), cli.SetupOptions{Pack: filePack(t, "")}, d)
	if err != nil {
		t.Fatal(err)
	}
	for name, fix := range map[string]string{"git": "Install git", "Claude Code": "claude", "GitHub CLI": "gh auth login"} {
		if it := itemNamed(t, r, name); it.State != setup.Missing || !strings.Contains(it.Fix, fix) {
			t.Errorf("%s = %+v, want missing with a fix naming %q", name, it, fix)
		}
	}
	d = setupDepsFor(t, nil)
	r, _ = walkSetup(t.Context(), cli.SetupOptions{Pack: filePack(t, "")}, d)
	for _, name := range []string{"git", "Claude Code", "GitHub CLI"} {
		if it := itemNamed(t, r, name); it.State != setup.Done {
			t.Errorf("%s = %+v, want done", name, it)
		}
	}
}

// A Linear pack needs its key; afm says where to put it, never asks.
func TestSetupSaysWhereTheTrackerKeyGoes(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, pack.FileName), []byte("[tracker]\nkind = \"linear\"\nteam = \"J\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := setupDepsFor(t, nil)
	d.verify = func(context.Context, pack.Pack, func(string) string) error { return errors.New("tracker says no") }
	r, err := walkSetup(t.Context(), cli.SetupOptions{Server: "team", Pack: dir, Check: true}, d)
	if err != nil {
		t.Fatal(err)
	}
	it := itemNamed(t, r, "LINEAR_API_KEY")
	if it.State != setup.Missing || !strings.Contains(it.Fix, filepath.Join(d.home, ".afm", "team", "env")) {
		t.Errorf("key item = %+v, want missing, naming the server's environment file", it)
	}
	if it := itemNamed(t, r, "passes its checks"); it.State != setup.Missing || !strings.Contains(it.Fix, "tracker says no") {
		t.Errorf("pack checks = %+v, want missing with why", it)
	}
	d.getenv = func(k string) string {
		if k == "LINEAR_API_KEY" {
			return "x"
		}
		return ""
	}
	r, _ = walkSetup(t.Context(), cli.SetupOptions{Pack: dir}, d)
	if it := itemNamed(t, r, "LINEAR_API_KEY"); it.State != setup.Done {
		t.Errorf("key item with the key set = %+v, want done", it)
	}
}

func TestSetupChecksDockerAndRepoAccessForAPacksStacks(t *testing.T) {
	t.Parallel()
	dir := writePack(t, "\n[stacks.web]\nrepo = \"acme/web\"\ncompose = [\"compose.yml\"]\nmemory = \"20g\"\n")
	d := setupDepsFor(t, nil)
	r, err := walkSetup(t.Context(), cli.SetupOptions{Pack: dir}, d)
	if err != nil {
		t.Fatal(err)
	}
	if it := itemNamed(t, r, "Docker"); it.State != setup.Missing || !strings.Contains(it.Fix, "Raise Docker's memory") {
		t.Errorf("Docker = %+v, want missing, asking for more memory", it)
	}
	if it := itemNamed(t, r, "acme/web"); it.State != setup.Done {
		t.Errorf("repo access = %+v, want done", it)
	}
	d.docker = func(context.Context) (resources.DockerMemory, error) {
		return resources.DockerMemory{}, errors.New("not running")
	}
	r, _ = walkSetup(t.Context(), cli.SetupOptions{Pack: dir}, d)
	if it := itemNamed(t, r, "Docker"); it.State != setup.Missing || !strings.Contains(it.Fix, "Start Docker") {
		t.Errorf("Docker = %+v, want missing, asking to start it", it)
	}
	// With no stacks, Docker is not needed and not checked.
	r, _ = walkSetup(t.Context(), cli.SetupOptions{Pack: filePack(t, "")}, d)
	for _, it := range r.Items {
		if strings.HasPrefix(it.Name, "Docker") {
			t.Errorf("a pack with no stacks checks %+v", it)
		}
	}
}

// The UI's Setup page shows the server's own report, checked only.
func TestServerSetupReportsItsOwnServerWithoutChangingIt(t *testing.T) {
	t.Parallel()
	d := setupDepsFor(t, nil)
	dir := filePack(t, "")
	report := serverSetup(cli.ServeOptions{Server: "team", Pack: dir}, d)
	r, err := report(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Server != "team" || r.Pack != dir || itemNamed(t, r, "servers.toml").State != setup.Missing {
		t.Errorf("report = %+v, want team's, with its missing entry", r)
	}
	if _, err := os.Stat(servers.Path(d.home)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("servers.toml written by the server's report (%v)", err)
	}
}

func TestSetupRefusesAPackThatDoesNotLoad(t *testing.T) {
	t.Parallel()
	if _, err := walkSetup(t.Context(), cli.SetupOptions{Pack: t.TempDir()}, setupDepsFor(t, nil)); err == nil {
		t.Error("walkSetup with no pack.toml = nil, want an error")
	}
}

func TestSetupFlagsAnEnvironmentFileOthersCanRead(t *testing.T) {
	t.Parallel()
	d := setupDepsFor(t, nil)
	if _, err := walkSetup(t.Context(), cli.SetupOptions{Server: "team"}, d); err != nil {
		t.Fatal(err)
	}
	env := filepath.Join(d.home, ".afm", "team", "env")
	if err := os.Chmod(env, 0o644); err != nil { //nolint:gosec // G302: the test makes it readable on purpose
		t.Fatal(err)
	}
	r, _ := walkSetup(t.Context(), cli.SetupOptions{Server: "team", Check: true}, d)
	if it := itemNamed(t, r, "only you can read"); it.State != setup.Missing || it.Fix != "run: chmod 600 "+env {
		t.Errorf("environment file = %+v, want missing with chmod 600", it)
	}
}

// fakeDocker puts a docker command ahead of tools on the PATH that knows
// only the images given, as docker image inspect does.
func fakeDocker(t *testing.T, tools []string, images ...string) []string {
	t.Helper()
	bin := t.TempDir()
	body := "#!/bin/sh\nfor a in \"$@\"; do last=$a; done\ncase \"$last\" in\n"
	for _, img := range images {
		body += "  " + img + ") exit 0;;\n"
	}
	body += "esac\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(body), 0o700); err != nil { //nolint:gosec // G306: a test's own script
		t.Fatal(err)
	}
	return []string{"PATH=" + bin + ":" + strings.TrimPrefix(tools[0], "PATH=")}
}

// A step naming an environment variable, a path or an image is checked by
// afm where the server reads them: the server's environment,
// the home directory or the pack's, and Docker's local images. Each reads
// done when the item is there and missing, with its instructions, when not.
func TestSetupStepChecksReadWhereTheServerLooks(t *testing.T) {
	t.Parallel()
	stepDone := setup.Item{Name: "Team item", State: setup.Done}
	stepMissing := setup.Item{Name: "Team item", State: setup.Missing, Fix: "Do the step."}
	tests := []struct {
		name  string
		step  string
		setUp func(t *testing.T, d *setupDeps, packDir string)
		want  setup.Item
	}{
		{name: "token set", step: `env = "TRACKER_TOKEN"`, setUp: withToken, want: stepDone},
		{name: "token unset", step: `env = "TRACKER_TOKEN"`, setUp: noSetUp, want: stepMissing},
		{name: "home path there", step: `path = "~/plugins"`, setUp: withHomePlugins, want: stepDone},
		{name: "home path absent", step: `path = "~/plugins"`, setUp: noSetUp, want: stepMissing},
		{name: "pack path there", step: `path = "plugins/team"`, setUp: withPackPlugins, want: stepDone},
		{name: "pack path absent", step: `path = "plugins/team"`, setUp: noSetUp, want: stepMissing},
		{name: "image built", step: `image = "acme/runner"`, setUp: withImage("acme/runner"), want: stepDone},
		{name: "image absent", step: `image = "acme/runner"`, setUp: withImage("acme/other"), want: stepMissing},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d := setupDepsFor(t, nil)
			dir := writePack(t, "\n[[setup]]\nname = \"Team item\"\ninstructions = \"Do the step.\"\n"+tt.step+"\n")
			tt.setUp(t, &d, dir)
			r, err := walkSetup(t.Context(), cli.SetupOptions{Pack: dir, Check: true}, d)
			if err != nil {
				t.Fatalf("walkSetup: %v", err)
			}
			if it := itemNamed(t, r, "Team item"); it != tt.want {
				t.Errorf("step = %+v, want %+v", it, tt.want)
			}
		})
	}
}

func noSetUp(*testing.T, *setupDeps, string) {}

func withToken(_ *testing.T, d *setupDeps, _ string) {
	d.getenv = func(k string) string { return map[string]string{"TRACKER_TOKEN": "x"}[k] }
}

func withHomePlugins(t *testing.T, d *setupDeps, _ string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(d.home, "plugins"), 0o750); err != nil {
		t.Fatal(err)
	}
}

func withPackPlugins(t *testing.T, _ *setupDeps, dir string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "plugins", "team"), 0o750); err != nil {
		t.Fatal(err)
	}
}

func withImage(image string) func(*testing.T, *setupDeps, string) {
	return func(t *testing.T, d *setupDeps, _ string) {
		t.Helper()
		d.env = fakeDocker(t, d.env, image)
	}
}

// The server's Setup page shows each row as its check ends: the
// first report has every row still checking, a quick row is done while a
// slow one still checks, and the last report has none checking.
func TestServerSetupReportsEachRowAsItsCheckEnds(t *testing.T) {
	t.Parallel()
	d := setupDepsFor(t, nil)
	dir := writePack(t, "\n[[setup]]\nname = \"Slow\"\ncheck = \"sleep 0.5\"\n\n[[setup]]\nname = \"Quick\"\ncheck = \"true\"\n")
	var seen []setup.Report
	r, err := serverSetup(cli.ServeOptions{Pack: dir}, d)(t.Context(), func(r setup.Report) { seen = append(seen, r) })
	if err != nil {
		t.Fatalf("serverSetup: %v", err)
	}
	checking := func(r setup.Report) int {
		n := 0
		for _, it := range r.Items {
			if it.State == setup.Checking {
				n++
			}
		}
		return n
	}
	if len(seen) < 2 || checking(seen[0]) != len(seen[0].Items) || checking(seen[len(seen)-1]) != 0 {
		t.Fatalf("reports = %+v, want the first all checking and the last none", seen)
	}
	early := false
	for _, s := range seen {
		early = early || (itemNamed(t, s, "Quick").State == setup.Done && itemNamed(t, s, "Slow").State == setup.Checking)
	}
	if !early {
		t.Errorf("reports = %+v, want one with Quick done while Slow still checks", seen)
	}
	if itemNamed(t, r, "Slow").State != setup.Done || checking(r) != 0 {
		t.Errorf("final report = %+v, want every row checked", r)
	}
}
