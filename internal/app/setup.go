package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/resources"
	"github.com/DesiPwr/agenticforeman/internal/servers"
	"github.com/DesiPwr/agenticforeman/internal/setup"
)

// setupDeps are what setup reads beyond the options: the home directory,
// the process environment, extra environment for every command (tests put
// fake tools on the PATH), Docker's memory and the pack's own checks.
type setupDeps struct {
	home   string
	getenv func(string) string
	env    []string
	docker func(ctx context.Context) (resources.DockerMemory, error)
	verify func(ctx context.Context, p pack.Pack, getenv func(string) string) error
	// binVersion is the version an afm binary reports; nil asks the binary.
	binVersion func(ctx context.Context, path string) string
}

// Setup does afm setup with the operator's environment.
func Setup(ctx context.Context, o cli.SetupOptions) (setup.Report, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return setup.Report{}, fmt.Errorf("find home directory: %w", err)
	}
	return walkSetup(ctx, o, setupDeps{home: home, getenv: os.Getenv, docker: resources.Docker{}.Memory, verify: verify})
}

// serverSetup is what a running server reports on its Setup page: its own
// setup, checked as afm setup --check does, never changed. progress, when
// not nil, is given the report each time a row's check ends.
func serverSetup(o cli.ServeOptions, d setupDeps) func(ctx context.Context, progress func(setup.Report)) (setup.Report, error) {
	return func(ctx context.Context, progress func(setup.Report)) (setup.Report, error) {
		return walkSetupEach(ctx, cli.SetupOptions{Server: o.Server, Pack: o.Pack, Check: true}, d, progress)
	}
}

// walkSetup checks a server's setup: its entry in servers.toml and its
// environment file when it is named, afm's own needs, then its pack's. With
// o.Check nothing is written and no fix runs.
func walkSetup(ctx context.Context, o cli.SetupOptions, d setupDeps) (setup.Report, error) {
	return walkSetupEach(ctx, o, d, nil)
}

// walkSetupEach is walkSetup telling progress the report as each row's
// check ends. Checks only run all at once: fixes ask the person one by one.
func walkSetupEach(ctx context.Context, o cli.SetupOptions, d setupDeps, progress func(setup.Report)) (setup.Report, error) {
	r := setup.Report{Server: o.Server}
	var srv servers.Server
	if o.Server != "" {
		var items []setup.Item
		var err error
		if srv, items, err = serverEntry(o, d.home); err != nil {
			return setup.Report{}, err
		}
		r.Items = items
	}
	p := pack.Default()
	if dir := cmp.Or(o.Pack, srv.Pack); dir != "" {
		var err error
		if p, err = pack.Load(dir); err != nil {
			return setup.Report{}, err //nolint:wrapcheck // pack errors name the file
		}
		r.Pack = p.Dir
	}
	env, err := envPairs(srv.EnvFile)
	if err != nil {
		return setup.Report{}, err
	}
	getenv := func(k string) string {
		for i := len(env) - 1; i >= 0; i-- {
			if env[i][0] == k {
				return env[i][1]
			}
		}
		return d.getenv(k)
	}
	run := setup.Shell{Dir: cmp.Or(p.Dir, d.home), Env: append(append([]string{}, d.env...), joined(env)...)}
	needs := envFileNeeds(srv.EnvFile)
	needs = append(needs, ownNeeds(p, srv, getenv, d)...)
	needs = append(needs, releaseNeeds(srv, d)...)
	needs = append(needs, packNeeds(p, getenv, d)...)
	if !o.Check {
		r.Items = append(r.Items, setup.Walk(ctx, needs, run, o.Confirm)...)
		return r, nil
	}
	first := len(r.Items)
	r.Items = append(r.Items, setup.Pending(needs)...)
	tell := func() {
		if progress != nil {
			progress(setup.Report{Server: r.Server, Pack: r.Pack, Items: slices.Clone(r.Items)})
		}
	}
	tell()
	setup.CheckAll(ctx, needs, run, func(i int, it setup.Item) {
		r.Items[first+i] = it
		tell()
	})
	return r, nil
}

// envPairs reads a server's environment file; none, or none yet, is no
// pairs. The values only ever reach the checks' environment.
func envPairs(path string) ([][2]string, error) {
	if path == "" {
		return nil, nil
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return servers.ReadEnvFile(path) //nolint:wrapcheck // the error names the file
}

func joined(pairs [][2]string) []string {
	out := make([]string, len(pairs))
	for i, p := range pairs {
		out[i] = p[0] + "=" + p[1]
	}
	return out
}

// ownNeeds are what afm itself needs: git, the Claude Code CLI logged in,
// gh logged in to an account that reaches the pack's repos, Docker with
// room for the pack's stacks, and the tracker's key.
func ownNeeds(p pack.Pack, srv servers.Server, getenv func(string) string, d setupDeps) []setup.Need {
	needs := []setup.Need{
		{Name: "git installed", Check: setup.Command("git --version"),
			Fix: "Install git, from https://git-scm.com/downloads or your package manager."},
		{Name: "Claude Code CLI logged in", Check: setup.Command("claude auth status"),
			Fix: "Install Claude Code, then run claude and log in with /login. afm runs agents on your own login and never reads it."},
		{Name: "GitHub CLI logged in", Check: setup.Command("gh auth status"),
			Fix: "Run gh auth login in a terminal, as the account that opens afm's pull requests."},
	}
	if t := p.Tracker; t.Kind == pack.KindGitHub && t.Repo != "" && !slices.ContainsFunc(p.Stacks, func(r pack.Recipe) bool { return r.Repo == t.Repo }) {
		needs = append(needs, setup.Need{
			Name: "GitHub account reaches the tracker's " + t.Repo, Check: setup.Command("gh repo view " + t.Repo + " --json name"),
			Fix: "Log gh in to an account that can write issues in " + t.Repo + " (gh auth switch), or set GH_TOKEN in " + keyPlace(srv) + ".",
		})
	}
	for _, r := range p.Stacks {
		needs = append(needs, setup.Need{
			Name: "GitHub account reaches " + r.Repo, Check: setup.Command("gh repo view " + r.Repo + " --json name"),
			Fix: "Log gh in to an account that can push to " + r.Repo + " (gh auth switch), or set GH_TOKEN in " + keyPlace(srv) + ".",
		})
	}
	if len(p.Stacks) > 0 {
		needs = append(needs, setup.Need{Name: "Docker running with memory for the pack's stacks", Check: dockerCheck(p, d)})
	}
	if p.Tracker.Kind == pack.KindLinear {
		needs = append(needs, setup.Need{
			Name:  "LINEAR_API_KEY set for the tracker",
			Check: func(context.Context, setup.Runner) error { return present(getenv, "LINEAR_API_KEY") },
			Fix:   "Put LINEAR_API_KEY=<your Linear API key> in " + keyPlace(srv) + ". afm reads it from there and never prints it.",
		})
	}
	return needs
}

// keyPlace is where the person should put a credential: the server's
// environment file, or else the shell that starts afm serve.
func keyPlace(srv servers.Server) string {
	if srv.EnvFile != "" {
		return srv.EnvFile
	}
	return "the environment of the shell that starts afm serve (or name a server with --server to keep it in that server's environment file)"
}

func present(getenv func(string) string, key string) error {
	if getenv(key) == "" {
		return fmt.Errorf("%s is not set", key)
	}
	return nil
}

// dockerCheck is done when Docker answers and has room for each of the
// pack's stacks.
func dockerCheck(p pack.Pack, d setupDeps) setup.Check {
	return func(ctx context.Context, _ setup.Runner) error {
		if _, err := d.docker(ctx); err != nil {
			return setup.Hint("Start Docker (Docker Desktop, or colima start), then run afm setup again.")
		}
		if w := (stackRoom{Docker: d.docker}).warnings(ctx, p.Stacks, 0); len(w) > 0 {
			return setup.Hint(strings.Join(w, " "))
		}
		return nil
	}
}

// packNeeds are the pack passing its own checks, then each setup step it
// declares, in its order.
func packNeeds(p pack.Pack, getenv func(string) string, d setupDeps) []setup.Need {
	if !p.Loaded() {
		return nil
	}
	needs := []setup.Need{{
		Name: "Pack " + p.Dir + " passes its checks",
		Check: func(ctx context.Context, _ setup.Runner) error {
			if err := d.verify(ctx, p, getenv); err != nil {
				return setup.Hint(fmt.Sprintf("%v. afm pack check --pack %s says more.", err, p.Dir))
			}
			return nil
		},
	}}
	for _, s := range p.Setup {
		n := setup.Need{Name: s.Name, Fix: s.Instructions, FixCommand: s.Fix}
		if s.Checked() {
			n.Check = stepCheck(s, p.Dir, getenv, d.home)
		}
		needs = append(needs, n)
	}
	return needs
}

// stepCheck is done when each check the step names passes: its command,
// its variable set in the server's environment, its path there, and its
// image in the local Docker, where the server's stacks find it.
func stepCheck(s pack.Step, packDir string, getenv func(string) string, home string) setup.Check {
	return func(ctx context.Context, run setup.Runner) error {
		if s.Env != "" {
			if err := present(getenv, s.Env); err != nil {
				return err
			}
		}
		if err := pathThere(s.Path, packDir, home); err != nil {
			return err
		}
		if err := imageThere(ctx, run, s.Image); err != nil {
			return err
		}
		if s.Check != "" {
			return run.Run(ctx, s.Check) //nolint:wrapcheck // the error only decides the state
		}
		return nil
	}
}

// pathThere is nil when a step's path exists, or it names none.
func pathThere(p, packDir, home string) error {
	if p == "" {
		return nil
	}
	path := stepPath(p, packDir, home)
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("stat %s: %w", path, err)
	}
	return nil
}

// imageThere is nil when a step's image is in the local Docker, or it
// names none.
func imageThere(ctx context.Context, run setup.Runner, image string) error {
	if image == "" {
		return nil
	}
	if err := run.Run(ctx, "docker image inspect --format '{{.Id}}' "+shellQuote(image)); err != nil {
		return fmt.Errorf("image %s is not in the local Docker: %w", image, err)
	}
	return nil
}

// stepPath is a step's path on this machine: from the home directory when
// it starts with ~/, else from the pack's directory when relative.
func stepPath(p, packDir, home string) string {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		return filepath.Join(home, rest)
	}
	if p == "~" {
		return home
	}
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(packDir, p)
}

// envFileNeeds asks that a server's environment file, where its
// credentials go, be readable by its owner alone.
func envFileNeeds(path string) []setup.Need {
	if path == "" {
		return nil
	}
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	return []setup.Need{{
		Name: "Environment file " + path + " only you can read",
		Check: func(context.Context, setup.Runner) error {
			info, err := os.Stat(path)
			if err != nil {
				return fmt.Errorf("stat %s: %w", path, err)
			}
			if info.Mode().Perm()&0o077 != 0 {
				return fmt.Errorf("%s is mode %v", path, info.Mode().Perm())
			}
			return nil
		},
		FixCommand: "chmod 600 " + path,
	}}
}

// serverEntry is the named server as setup leaves it, with how its entry
// in servers.toml and its environment file stand. A new server gets a free
// address and its own token, store and environment file under ~/.afm.
func serverEntry(o cli.SetupOptions, home string) (servers.Server, []setup.Item, error) {
	path := servers.Path(home)
	list, err := servers.Load(path, home)
	if err != nil {
		return servers.Server{}, nil, err //nolint:wrapcheck // the error names the file
	}
	old, findErr := list.Find(o.Server)
	want := old
	if findErr != nil {
		want = newServer(o.Server, list, home)
	}
	if o.Pack != "" {
		abs, err := filepath.Abs(o.Pack)
		if err != nil {
			return servers.Server{}, nil, fmt.Errorf("pack %s: %w", o.Pack, err)
		}
		want.Pack = abs
	}
	entry := setup.Item{Name: "Server " + o.Server + " in ~/.afm/servers.toml", State: setup.Done}
	switch {
	case findErr == nil && want == old:
	case o.Check:
		entry.State, entry.Fix = setup.Missing, "run: "+setupCommandFor(o)
	default:
		if err := servers.Save(path, home, want); err != nil {
			return servers.Server{}, nil, err //nolint:wrapcheck // the error names the file
		}
		entry.State = setup.Fixed
	}
	items := []setup.Item{entry}
	if want.EnvFile != "" {
		env, err := envFileItem(want.EnvFile, o)
		if err != nil {
			return servers.Server{}, nil, err
		}
		items = append(items, env)
	}
	return want, items, nil
}

// setupCommandFor is the afm setup command that writes what o asks for.
func setupCommandFor(o cli.SetupOptions) string {
	cmd := "afm setup --server " + o.Server
	if o.Pack != "" {
		cmd += " --pack " + o.Pack
	}
	return cmd
}

// envFileItem makes a server's environment file when it has none, empty
// but for a note on what goes in it; it never holds a value afm wrote.
func envFileItem(path string, o cli.SetupOptions) (setup.Item, error) {
	it := setup.Item{Name: "Environment file " + path, State: setup.Done}
	if _, err := os.Stat(path); err == nil {
		return it, nil
	}
	if o.Check {
		it.State, it.Fix = setup.Missing, "run: "+setupCommandFor(o)
		return it, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return it, fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	note := "# KEY=VALUE lines that afm serve --server " + o.Server + " sets before it starts,\n" +
		"# such as tracker keys. Keep this file mode 600; afm never prints its values.\n"
	if err := os.WriteFile(path, []byte(note), 0o600); err != nil {
		return it, fmt.Errorf("create %s: %w", path, err)
	}
	it.State = setup.Fixed
	return it, nil
}

// firstNamedPort is where named servers start: the default server has the
// port before it.
const firstNamedPort = 7766

// newServer is a new server's entry: the first port from firstNamedPort no
// named server has, and its own files under ~/.afm/<name>.
func newServer(name string, list servers.List, home string) servers.Server {
	used := map[string]bool{}
	for _, s := range list {
		used[s.Addr] = true
	}
	port := firstNamedPort
	for used[fmt.Sprintf("127.0.0.1:%d", port)] {
		port++
	}
	dir := filepath.Join(home, ".afm", name)
	return servers.Server{
		Name: name, Addr: fmt.Sprintf("127.0.0.1:%d", port),
		TokenFile: filepath.Join(dir, "api.token"), Store: filepath.Join(dir, "afm.db"), EnvFile: filepath.Join(dir, "env"),
	}
}
