package app

import (
	"cmp"
	"context"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/link"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerjoin"
	"github.com/DesiPwr/agenticforeman/internal/workers"
)

// unnamedServer is how machines name a server started without --server.
const unnamedServer = "default"

// identityFile is where the conductor keeps its key, beside its store, so
// each store's server proves itself with its own. One key serves both the
// link to workers and joining, so the fingerprint a
// join link names is the one afm worker connect pins.
func identityFile(storePath string) string {
	return filepath.Join(filepath.Dir(storePath), "link", "conductor.key")
}

// workerSides sets up cfg's two sides of worker machines: joining and
// approval and the link to them, which runs until the
// returned stop is called or ctx ends. Machines join on the link's port,
// the one other machines reach, once serveJoin is given the API's join
// handler.
func workerSides(ctx context.Context, b *backend, o cli.ServeOptions, st *store.Store, cfg *api.ServerConfig, log *slog.Logger) (serveJoin func(http.Handler), stop func(), err error) {
	linkCtx, stop := context.WithCancel(ctx)
	// The watch over worker machines: their check-ins, going
	// away and self-tests, and taking back their work. Machines reach it
	// over the link, their key proving which machine each is.
	// Tickets placed on a worker wait at the server's one desk for it to
	// ask for work, however the run placed them; the watch times,
	// requeues and takes back each lease through that desk, so the build
	// waiting on it is placed again.
	desk := b.desk()
	b.fleet = startFleet(linkCtx, o, st, desk, log)
	b.builds = &workerBuilds{
		desk: desk, placer: roomPlacer(st, cmp.Or(o.Server, unnamedServer)), machines: st,
		versions: link.Versions{AFM: o.Version, Pack: link.PackVersion(ctx, o.Pack)}, health: b.fleet,
	}
	cfg.Presence = fleetAPI(b.fleet, st)
	exe, _ := os.Executable()
	// Workers send their resources over the link, their
	// check-ins, and everything their builds send: asking for
	// work, events, results, and their agents' hub calls, hooks and pushes,
	// to the desk the run placed the ticket at, as the machine
	// their key proved.
	links, err := startConductorLink(linkCtx, o, st, log, linkDeps{
		firewall: link.SystemFirewall(), bin: exe, resources: b.ReportResources,
		next: api.MachineHandler(cfg.Presence, b, provedMachine, log),
	})
	if err != nil {
		stop()
		return nil, nil, err
	}
	w, err := newWorkers(b, o, links.JoinAddresses(), cfg.Servers, log)
	if err != nil {
		stop()
		return nil, nil, err
	}
	cfg.Workers, cfg.WorkerLinks = w, links
	// Setup's remote resources screens, and the pause of each
	// drained machine while serve runs.
	cfg.WorkerFleet = w
	go settleDrains(linkCtx, w, drainEvery, log)
	return func(h http.Handler) { links.ServeJoin(linkCtx, h, log) }, stop, nil
}

// provedMachine is the machine a link request's key proved.
func provedMachine(r *http.Request) (string, bool) {
	m, ok := link.MachineFrom(r.Context())
	return m.Name, ok
}

// newWorkers is the server's side of machines joining: its join
// link names joinAt, where other machines reach it, its servers are this
// one and the operator's other named servers that answer, and machines may
// offer the repos of its kept projects.
func newWorkers(b *backend, o cli.ServeOptions, joinAt []string, links func(context.Context) []api.ServerLink, log *slog.Logger) (*workers.Service, error) {
	key, err := link.LoadOrCreate(identityFile(o.Store))
	if err != nil {
		return nil, err //nolint:wrapcheck // it names the file
	}
	id, err := workerjoin.IdentityOf(key)
	if err != nil {
		return nil, err //nolint:wrapcheck // it says what is wrong
	}
	return workers.New(workers.Config{ //nolint:wrapcheck // its errors read on their own
		Store: b.st, Identity: id, Server: cmp.Or(o.Server, unnamedServer), Version: o.Version, Log: log,
		Addresses: joinAt,
		Servers: func(ctx context.Context) []string {
			if links == nil {
				return nil
			}
			var names []string
			for _, l := range links(ctx) {
				names = append(names, l.Name)
			}
			return names
		},
		Repos:   func(ctx context.Context) ([]string, error) { return projectRepos(ctx, b) },
		Reclaim: deskOf(b),
	})
}

// deskOf is the desk of worker builds the operator's pause and remove
// take leases back through, so the build waiting on each ends and its
// ticket is placed again; nil, the record alone, when there is none.
func deskOf(b *backend) workers.Reclaimer {
	if b.builds == nil || b.builds.desk == nil {
		return nil
	}
	return b.builds.desk
}

// projectRepos are the GitHub repos of every kept project.
func projectRepos(ctx context.Context, b *backend) ([]string, error) {
	ps, err := b.Projects(ctx)
	if err != nil {
		return nil, err
	}
	var repos []string
	for _, p := range ps {
		if p.Options.GitHubRepo != "" {
			repos = append(repos, p.Options.GitHubRepo)
		}
		for _, r := range p.Repos {
			if r.GitHubRepo != "" {
				repos = append(repos, r.GitHubRepo)
			}
		}
	}
	return repos, nil
}
