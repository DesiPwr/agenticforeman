package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/link"
)

// WorkerConnectOptions are what afm worker connect is told: this
// machine's name, the conductor's addresses and key fingerprint, this
// machine's own key file (empty for the default), the afm it runs, its
// pack's clone and render command, the repos it serves and where it warms
// them, how it updates afm (a GitHub repo, a clone and remote of afm, and
// where afm is installed; no GitHub repo leaves updating to its owner),
// and how often it reports.
type WorkerConnectOptions struct {
	Name        string
	Conductors  []string
	Fingerprint string
	Key         string
	Version     string
	Pack        string
	PackRender  string
	Repos       []link.Repo
	WarmDir     string
	GitHubRepo  string
	AFMRepo     string
	Remote      string
	To          string
	// AFMGHUser is a gh account signed in on this machine that reads afm's
	// repo for updates, when the machine's own login (the one that pushes
	// to the repos it builds) cannot. It is never used for those repos.
	AFMGHUser string
	Every     time.Duration
	// CheckInEvery is how often the machine checks in with the conductor's
	// watch; zero is every five seconds.
	CheckInEvery time.Duration
}

// WorkerConnectFunc keeps this machine linked to its conductor until ctx
// ends.
type WorkerConnectFunc func(ctx context.Context, o WorkerConnectOptions) error

func (a App) workerConnect(ctx context.Context, args []string) int {
	o := WorkerConnectOptions{Version: a.Version}
	var conductors, repos listFlag
	fs := flag.NewFlagSet("afm worker connect", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	fs.StringVar(&o.Name, "name", "", "this machine's name, as it joined (required)")
	fs.Var(&conductors, "conductor", "an address of the conductor, host:port; repeat for each (required)")
	fs.StringVar(&o.Fingerprint, "fingerprint", "", "the conductor's key fingerprint, SHA256:... (required)")
	fs.StringVar(&o.Key, "key", "", "this machine's key for the link (default ~/.afm/link/worker.key)")
	fs.StringVar(&o.Pack, "pack", "", "this machine's clone of the pack, fetched with its owner's own access")
	fs.StringVar(&o.PackRender, "pack-render", "", "a command run in the pack after it updates, rendering it with the owner's own keys")
	fs.Var(&repos, "repo", "a repo this machine serves, owner/name=remote[,stack=compose file]; repeat for each")
	fs.StringVar(&o.WarmDir, "warm-dir", "", "where repos are cloned ahead of time (default ~/.afm/warm)")
	fs.StringVar(&o.GitHubRepo, "github-repo", "", "afm's GitHub repository, owner/name, to update afm to the conductor's release (default: the owner updates it)")
	fs.StringVar(&o.AFMRepo, "afm-repo", ".", "a clone of afm's repository, where release tags are fetched")
	fs.StringVar(&o.Remote, "remote", "origin", "the git remote of afm's clone to fetch tags from")
	fs.StringVar(&o.To, "to", "", "where afm is installed (default ~/.afm/bin/afm)")
	fs.StringVar(&o.AFMGHUser, "afm-gh-user", "", "a gh account signed in on this machine that can read afm's repository, used only to read its releases and CI "+
		"when this machine's own GitHub login cannot (default: this machine's own login)")
	fs.DurationVar(&o.Every, "every", 0, "how often to report to the conductor (default 30s)")
	fs.DurationVar(&o.CheckInEvery, "check-in-every", 0, "how often to check in with the conductor, which takes this machine's work back when it goes silent (default 5s)")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	o.Conductors = conductors.values
	if err := checkConnect(o, fs.Args()); err != nil {
		fmt.Fprintf(a.Stderr, "afm worker connect: %v\n", err)
		return exitUsage
	}
	for _, r := range repos.values {
		repo, err := parseRepo(r)
		if err != nil {
			fmt.Fprintf(a.Stderr, "afm worker connect: %v\n", err)
			return exitUsage
		}
		o.Repos = append(o.Repos, repo)
	}
	if a.WorkerConnectFn == nil {
		fmt.Fprintln(a.Stderr, "afm worker connect: this afm cannot connect to a conductor")
		return exitFailed
	}
	if err := a.WorkerConnectFn(ctx, o); err != nil {
		fmt.Fprintf(a.Stderr, "afm worker connect: %v\n", err)
		return exitFailed
	}
	return exitOK
}

func checkConnect(o WorkerConnectOptions, rest []string) error {
	switch {
	case len(rest) > 0:
		return fmt.Errorf("unexpected argument %q", rest[0])
	case o.Name == "":
		return fmt.Errorf("--name is required")
	case len(o.Conductors) == 0:
		return fmt.Errorf("--conductor is required")
	case o.Fingerprint == "":
		return fmt.Errorf("--fingerprint is required: the conductor's key, which afm serve --workers-addr prints")
	}
	return nil
}

// parseRepo reads owner/name=remote[,stack=file].
func parseRepo(v string) (link.Repo, error) {
	name, rest, ok := strings.Cut(v, "=")
	if !ok || name == "" || rest == "" {
		return link.Repo{}, fmt.Errorf("--repo %q: want owner/name=remote[,stack=compose file]", v)
	}
	parts := strings.Split(rest, ",")
	r := link.Repo{Name: name, Remote: parts[0]}
	for _, p := range parts[1:] {
		stack, ok := strings.CutPrefix(p, "stack=")
		if !ok {
			return link.Repo{}, fmt.Errorf("--repo %q: unknown setting %q, only stack= is known", v, p)
		}
		r.Stack = stack
	}
	return r, nil
}

// workerLink does afm worker link [machine]: every machine's link and the
// conductor's, or one machine's.
func (a App) workerLink(ctx context.Context, args []string) int {
	server, args, err := takeServer(args)
	if err == nil && len(args) > 1 {
		err = fmt.Errorf("give one machine, or none for every machine")
	}
	if err != nil {
		fmt.Fprintf(a.Stderr, "afm worker link: %v\n", err)
		return exitUsage
	}
	if a.Connect == nil {
		fmt.Fprintln(a.Stderr, "afm worker link: no API to call")
		return exitFailed
	}
	c, err := a.Connect(server)
	if err == nil {
		err = showLinks(ctx, c, args, a.Stdout)
	}
	if err != nil {
		fmt.Fprintf(a.Stderr, "afm worker link: %v\n", err)
		return exitFailed
	}
	return exitOK
}

func showLinks(ctx context.Context, c *api.Client, args []string, w io.Writer) error {
	if len(args) == 1 {
		l, err := c.WorkerLink(ctx, args[0])
		if err != nil {
			return err //nolint:wrapcheck // the API's error names the machine
		}
		return writeLink(w, l)
	}
	list, err := c.WorkerLinks(ctx)
	if err != nil {
		return err //nolint:wrapcheck // the API's error says what failed
	}
	var b strings.Builder
	if list.Listening {
		fmt.Fprintf(&b, "Listening for workers at %s, key %s\n", strings.Join(list.Addresses, ", "), list.Fingerprint)
	} else {
		b.WriteString("Not listening for workers: start afm serve with --workers-addr\n")
	}
	if list.Firewall != "" {
		fmt.Fprintf(&b, "Firewall: %s\n", list.Firewall)
	}
	fmt.Fprintf(&b, "The conductor runs afm %s, pack %s\n", none(list.Conductor.AFM), none(list.Conductor.Pack))
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	for _, l := range list.Machines {
		if _, err := io.WriteString(w, "\n"); err != nil {
			return fmt.Errorf("write: %w", err)
		}
		if err := writeLink(w, l); err != nil {
			return err
		}
	}
	return nil
}

func writeLink(w io.Writer, l link.Link) error {
	var b strings.Builder
	if l.Route == "" {
		fmt.Fprintf(&b, "%s (%s): no route yet\n", l.Machine, l.State)
	} else {
		across := "over the " + string(l.Kind)
		if l.Kind == link.KindThisMachine {
			across = "on this machine"
		}
		fmt.Fprintf(&b, "%s (%s): route %s %s\n  why: %s\n", l.Machine, l.State, l.Route, across, l.Why)
	}
	fmt.Fprintf(&b, "  addresses: %s\n", none(strings.Join(l.Addresses, ", ")))
	work := "takes work"
	if !l.Work {
		work = "no work: " + l.Needs
	}
	fmt.Fprintf(&b, "  afm %s, pack %s: %s\n", none(l.AFMVersion), none(l.PackVersion), work)
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	return nil
}

func none(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}
