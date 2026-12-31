package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"syscall"

	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/claudecli"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/fleet"
	"github.com/DesiPwr/agenticforeman/internal/link"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/release"
	agentrt "github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/servers"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// WorkerConnect keeps this machine linked to its conductor until ctx ends:
// it reports every address it has, uses the fastest route to the
// conductor, finds it again by its key when it moves, stays on its afm and
// pack, and warms up its repos while it holds no ticket. It sends the
// conductor its resources too, now and about every 30 seconds,
// checks in with it every few seconds and builds the tickets it grants.
func WorkerConnect(ctx context.Context, o cli.WorkerConnectOptions) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("find home directory: %w", err)
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	return runWorker(ctx, o, home, log, workerConnectDeps(log))
}

// workerDeps are what a connected worker reads for its reports, this
// machine and its plan usage by the claude probe, and the runtime its
// builders run on, nil for Claude Code.
type workerDeps struct {
	reading workerReading
	probe   func(ctx context.Context) (claudecli.Probe, error)
	rt      agentrt.Runtime
}

// workerConnectDeps are afm worker connect's own: this machine read by
// the system, plan usage by `claude -p /usage` on the owner's own login,
// the probe the conductor reads its own usage by, and builders on Claude
// Code.
func workerConnectDeps(log *slog.Logger) workerDeps {
	return workerDeps{reading: systemReading(log), probe: probeUsage(pack.Pack{})}
}

// workerMaxBuilds is the most tickets a worker builds at once on its own
// count; the conductor places no more on it than the slots its owner
// allowed, so this only bounds a mistake.
const workerMaxBuilds = 16

// runWorker is WorkerConnect with this machine's home, log, readings and
// builders' runtime given. Besides the keeper's reports and warming repos
// while it builds none, it sends its resources, checks in with
// the conductor's watch, saying it is going away as it stops, and builds
// the tickets the conductor grants it.
func runWorker(ctx context.Context, o cli.WorkerConnectOptions, home string, log *slog.Logger, deps workerDeps) error {
	d, err := workerDialer(o, home, log)
	if err != nil {
		return err
	}
	var builds *fleet.Builds
	busy := func() int { return builds.Busy() }
	k, w, c, err := keeperOver(o, d, home, log, busy)
	if err != nil {
		return err
	}
	wb, err := newWorkerBuilder(home, o.Repos, deps.rt, log)
	if err != nil {
		return err
	}
	relay, err := wb.linkTo(ctx, o, d, home, log)
	if err != nil {
		return err
	}
	defer relay()
	client := conductorClient(o, d)
	checkIns := fleet.NewCheckIns(fleet.CheckInsConfig{
		Machine: o.Name, Conductor: client, Every: o.CheckInEvery, Test: fleet.SelfTester{}.Run, Log: log,
		Leases: func() []string { return builds.Leases() }, Busy: busy,
		Drop: func(ctx context.Context, l workerproto.LeaseRevoked) { builds.Drop(ctx, l) },
	})
	builds = wb.builds(o.Name, workerMaxBuilds, client, checkIns)
	// The link client is the sender: the conductor knows the machine by its
	// key. Only figures leave this machine.
	stop := deps.reading.from(newWorkerSource(deps.probe)).start(ctx, o.Name, c, capacity.DefaultReportEvery, log)
	defer stop()
	go w.RunWhenIdle(ctx, busy)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		checkIns.Run(ctx, sleepWatch(ctx, runtime.GOOS))
	}()
	go func() {
		defer wg.Done()
		builds.Run(ctx)
	}()
	k.Run(ctx)
	wg.Wait()
	return nil
}

// conductorClient is the machine's way to its conductor's watch and desk
// over the link d keeps. The link's TLS key names the machine; the host
// is the dialer's, so any name serves.
func conductorClient(o cli.WorkerConnectOptions, d *link.Dialer) *fleet.Client {
	return &fleet.Client{Base: "https://conductor", HTTP: d.HTTPClient(), Machine: o.Name}
}

// sleepWatch carries word that this Mac is about to sleep or have its lid
// closed, so the conductor takes its work back at once; on other systems
// it carries none, and the check-in timeout covers a sleep.
func sleepWatch(ctx context.Context, goos string) <-chan string {
	if goos != "darwin" {
		return nil
	}
	return fleet.SleepWatch{}.Watch(ctx)
}

// workerKeeper builds the keeper, warmer and link client o describes. busy
// counts the tickets this machine holds; nil holds none.
func workerKeeper(o cli.WorkerConnectOptions, home string, log *slog.Logger, busy func() int) (*link.Keeper, *link.Warmer, *link.Client, error) {
	d, err := workerDialer(o, home, log)
	if err != nil {
		return nil, nil, nil, err
	}
	return keeperOver(o, d, home, log, busy)
}

// workerDialer is the machine's way to its conductor, with its link key.
func workerDialer(o cli.WorkerConnectOptions, home string, log *slog.Logger) (*link.Dialer, error) {
	id, err := link.LoadOrCreate(cmp.Or(o.Key, filepath.Join(home, ".afm", "link", "worker.key")))
	if err != nil {
		return nil, err //nolint:wrapcheck // the error names the key file
	}
	// The owner approves this key when the machine joins, so it is said.
	log.Info("this machine's link key", "fingerprint", id.Fingerprint())
	return link.NewDialer(id, o.Fingerprint, o.Conductors, link.DialerOptions{
		OnChoose: func(c link.Choice) { log.Info("route to the conductor", "route", c.Route.Addr, "why", c.Why) },
	}), nil
}

// keeperOver builds the keeper over d, the warmer o describes, and the
// link client the keeper and the resources reports send by.
func keeperOver(o cli.WorkerConnectOptions, d *link.Dialer, home string, log *slog.Logger, busy func() int) (*link.Keeper, *link.Warmer, *link.Client, error) {
	update, err := workerUpdate(o, home)
	if err != nil {
		return nil, nil, nil, err
	}
	var pack *link.Pack
	if o.Pack != "" {
		pack = &link.Pack{Dir: o.Pack, Render: o.PackRender}
	}
	c := link.NewClient(d)
	k := link.NewKeeper(link.KeeperOptions{
		Machine: o.Name, Client: c, Addresses: localHosts(), AFMVersion: o.Version, Pack: pack,
		Busy: busy, Update: update, Every: o.Every, Log: log,
		Beacons: func() []string { return link.BeaconTargets(conductorPort(o.Conductors), d.Addresses()) },
	})
	repos := o.Repos
	w := &link.Warmer{
		Root: cmp.Or(o.WarmDir, filepath.Join(home, ".afm", "warm")), Repos: func() []link.Repo { return repos },
		Stacks: link.Compose{}, Log: log,
	}
	return k, w, c, nil
}

// workerUpdate installs the conductor's afm tag and starts that afm in
// this one's place, which rejoins: nil when no GitHub repo was given, so
// the keeper tells the owner to update instead.
func workerUpdate(o cli.WorkerConnectOptions, home string) (func(context.Context, string) error, error) {
	if o.GitHubRepo == "" {
		return nil, nil
	}
	cfg := workerUpdaterConfig(o, home)
	u, err := release.NewUpdater(cfg)
	if err != nil {
		return nil, err //nolint:wrapcheck // configuration errors read on their own
	}
	return func(ctx context.Context, tag string) error {
		if _, err := u.UpdateTo(ctx, o.Version, tag); err != nil {
			return updateFailure(o, err)
		}
		return restartAs(cfg.InstallPath)
	}, nil
}

// workerUpdaterConfig installs afm without its web UI, reading afm's repo
// as the gh account o names for it, if any.
func workerUpdaterConfig(o cli.WorkerConnectOptions, home string) release.UpdaterConfig {
	return release.UpdaterConfig{Repo: o.AFMRepo, Remote: o.Remote, GitHubRepo: o.GitHubRepo,
		InstallPath: cmp.Or(o.To, servers.DefaultBin(home)), NoUI: true, GHUser: o.AFMGHUser}
}

// updateFailure is why the update failed, as the worker's owner reads it
// in its reason for taking no work: a refused login names the setting that
// fixes it, since every new release stops the worker the same way.
func updateFailure(o cli.WorkerConnectOptions, err error) error {
	if !errors.Is(err, release.ErrRepoUnreadable) {
		return err
	}
	if o.AFMGHUser == "" {
		return fmt.Errorf("could not read the afm repo %s with this machine's GitHub login: start afm worker connect with "+
			"--afm-gh-user <a gh account signed in here that can read it> (%w)", o.GitHubRepo, err)
	}
	return fmt.Errorf("could not read the afm repo %s as gh account %s: give --afm-gh-user a gh account that can read it (%w)",
		o.GitHubRepo, o.AFMGHUser, err)
}

// restartAs runs the afm at bin in this process's place, with its
// arguments, so the updated worker rejoins with no one starting it.
func restartAs(bin string) error {
	args := append([]string{bin}, os.Args[1:]...)
	//nolint:gosec // G204: the afm this worker just installed
	if err := syscall.Exec(bin, args, os.Environ()); err != nil {
		return fmt.Errorf("start the updated afm %s: %w", bin, err)
	}
	return nil
}

// localHosts are this machine's addresses, without a port: a worker
// listens on none.
func localHosts() []string {
	var out []string
	for _, a := range link.LocalAddresses(0) {
		if host, _, err := net.SplitHostPort(a); err == nil {
			out = append(out, host)
		}
	}
	return out
}

// conductorPort is the port of the conductor's first address, where its
// beacon answers too.
func conductorPort(addrs []string) int {
	for _, a := range addrs {
		if _, p, err := net.SplitHostPort(a); err == nil {
			if n, err := strconv.Atoi(p); err == nil {
				return n
			}
		}
	}
	return 0
}
