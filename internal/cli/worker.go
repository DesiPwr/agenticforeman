package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// workerCommand is one subcommand of afm worker and the worker part that
// builds it (api.WorkerParts).
type workerCommand struct {
	Name string
	Part string
	What string
}

// workerCommands are afm worker's subcommands, in the order a machine
// meets them.
var workerCommands = []workerCommand{
	{"join", "workers-1", "ask a conductor for this machine to join, by its join link, offering slots, repos and hours"},
	{"connect", "workers-5", "keep this machine linked to its conductor, on its afm and pack, warming up while idle"},
	{"list", "workers-1", "list the machines that joined or asked to"},
	{"approve", "workers-1", "approve a machine that asked to join, as recommended or with less than it offered"},
	{"decline", "workers-1", "decline a machine that asked to join"},
	{"set", "workers-1", "change which servers a machine serves, and its slots, repos or hours"},
	{"remove", "workers-1", "remove a machine: its key is refused from its next call and its tickets come back"},
	{"link", "workers-1", "show the join link, make a new one, turn it off or set how long links last; with a machine, or none, the links to machines"},
	{"timings", "workers-6", "export each ticket's step times (start, stack, build, checks, review, pull request) per machine, and a machine's speed against the conductor"},
	{"figures", "workers-4", "show or set how many hours workers' figures stay at full detail before they are thinned to one an hour"},
}

// workerRunWhat is what afm worker run does, built beside the
// subcommands other parts build.
const workerRunWhat = "run this machine as a worker of a conductor: ask for work and build what it is granted"

// builtWorkerCommands are the subcommands that call the conductor's API.
var builtWorkerCommands = []string{"list", "approve", "decline", "set", "remove", "link", "timings", "figures"}

func workerUsage() string {
	var b strings.Builder
	b.WriteString("Usage: afm worker <subcommand>\n\nWorker machines:\n")
	fmt.Fprintf(&b, "  %-8s %s\n", "run", workerRunWhat)
	for _, c := range workerCommands {
		fmt.Fprintf(&b, "  %-8s %s\n", c.Name, c.What)
	}
	b.WriteString(`
  afm worker join <link> [--name NAME] [--slots N] [--repos a,b] [--servers a,b] [--hours H] [--no-wait]
  afm worker list
  afm worker approve <name> [--servers a,b|all|none] [--slots N] [--repos a,b] [--hours H]
  afm worker decline <name> [--why TEXT]
  afm worker set <name> [--servers a,b|all|none] [--slots N] [--repos a,b] [--hours H]
  afm worker remove <name> [--why TEXT]
  afm worker link [--new] [--off] [--hours N]
  afm worker link [machine]
  afm worker timings [machine] [--json]
  afm worker figures [--hours N]
`)
	return b.String()
}

// workerCommand does afm worker: join, connect and run on this
// machine, the operator's subcommands through the conductor's API, and
// the rest say which worker part builds them.
func (a App) workerCommand(ctx context.Context, args []string) int {
	if len(args) > 0 && args[0] == "run" {
		return a.workerRunCommand(ctx, args[1:])
	}
	if len(args) == 0 {
		fmt.Fprint(a.Stderr, workerUsage())
		return exitUsage
	}
	if slices.Contains([]string{"help", "-h", "--help"}, args[0]) {
		fmt.Fprint(a.Stdout, workerUsage())
		return exitOK
	}
	i := slices.IndexFunc(workerCommands, func(c workerCommand) bool { return c.Name == args[0] })
	if i < 0 {
		fmt.Fprintf(a.Stderr, "afm worker: unknown subcommand %q\n\n%s", args[0], workerUsage())
		return exitUsage
	}
	switch args[0] {
	case "connect":
		return a.workerConnect(ctx, args[1:])
	case "link":
		return a.linkCommand(ctx, args)
	}
	c := workerCommands[i]
	switch {
	case c.Name == "join":
		return a.joinCommand(ctx, args[1:])
	case slices.Contains(builtWorkerCommands, c.Name):
		return a.apiCommand(ctx, "", "worker", args)
	}
	fmt.Fprintf(a.Stderr, "afm worker %s: %s\n", c.Name, api.NotBuiltMessage("afm worker "+c.Name, c.Part))
	return exitFailed
}

// linkCommand does afm worker link. With --new, --off or --hours it
// changes the join link; naming a machine, it shows that
// machine's link; with neither, the join link and then every
// machine's link.
func (a App) linkCommand(ctx context.Context, args []string) int {
	_, rest, err := takeServer(args[1:])
	if err != nil {
		return a.workerLink(ctx, args[1:])
	}
	joinFlag := slices.ContainsFunc(rest, func(s string) bool { return strings.HasPrefix(s, "-") })
	switch {
	case joinFlag:
		return a.apiCommand(ctx, "", "worker", args)
	case len(rest) > 0:
		return a.workerLink(ctx, args[1:])
	}
	if code := a.apiCommand(ctx, "", "worker", args); code != exitOK {
		return code
	}
	fmt.Fprintln(a.Stdout)
	return a.workerLink(ctx, args[1:])
}

// parseWorker parses the operator's afm worker subcommands.
func (a App) parseWorker(args []string) (apiCall, error) {
	sub, rest := args[0], args[1:]
	by := a.operator()
	switch sub {
	case "list":
		if len(rest) > 0 {
			fmt.Fprintln(a.Stderr, "afm worker list: takes no arguments")
			return nil, errUsage
		}
		return func(ctx context.Context, c *api.Client, w io.Writer) error {
			ms, err := c.Workers(ctx)
			if err != nil {
				return err //nolint:wrapcheck // the server says why
			}
			return writeWorkers(w, ms)
		}, nil
	case "approve", "set":
		return a.parseAllow(sub, rest, by)
	case "decline", "remove":
		return a.parseEnd(sub, rest, by)
	case "link":
		return a.parseLink(rest, by)
	case "timings":
		return a.parseTimings(rest)
	case "figures":
		return a.parseFigures(rest, by)
	}
	return nil, errUsage
}

// parseFigures parses afm worker figures: with --hours it sets
// how long workers' figures stay at full detail, and either way it says
// the window.
func (a App) parseFigures(args []string, by string) (apiCall, error) {
	fs := flag.NewFlagSet("afm worker figures", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	hours := fs.Int("hours", 0, "how many hours workers' figures stay at full detail (a setting)")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		fmt.Fprintln(a.Stderr, "afm worker figures: usage: afm worker figures [--hours N]")
		return nil, errUsage
	}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		var v api.FiguresWindow
		var err error
		if *hours != 0 {
			v, err = c.SetFiguresWindow(ctx, *hours, by)
		} else {
			v, err = c.FiguresWindow(ctx)
		}
		if err != nil {
			return err //nolint:wrapcheck // the server says why
		}
		_, err = fmt.Fprintf(w, "Workers' figures stay at full detail for %d hours, then one an hour is kept, and they are kept %d days in all. "+
			"Set it, 1 to %d hours, with afm worker figures --hours N.\n", v.Hours, v.KeptDays, v.MaxHours)
		return err //nolint:wrapcheck // a write to the terminal
	}, nil
}

func (a App) operator() string {
	if u := a.getenv("USER"); u != "" {
		return u
	}
	return "operator"
}

// named takes the machine's name, which comes first, then parses the
// flags after it.
func (a App) named(fs *flag.FlagSet, args []string) (string, error) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		fmt.Fprintf(a.Stderr, "%s: name the machine first\n", fs.Name())
		return "", errUsage
	}
	if err := fs.Parse(args[1:]); err != nil {
		return "", errUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(a.Stderr, "%s: unexpected %q\n", fs.Name(), fs.Arg(0))
		return "", errUsage
	}
	return args[0], nil
}

// csvFlag is a comma-separated list flag that knows whether it was given.
type csvFlag struct {
	set  bool
	list []string
}

func (l *csvFlag) String() string { return strings.Join(l.list, ",") }

// Set reads a,b; "none" is the empty list and "all" every server.
func (l *csvFlag) Set(v string) error {
	l.set = true
	switch strings.TrimSpace(v) {
	case "none", "":
		l.list = []string{}
		return nil
	case "all":
		l.list = []string{"*"}
		return nil
	}
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			l.list = append(l.list, p)
		}
	}
	return nil
}

func (l *csvFlag) ptr() *[]string {
	if !l.set {
		return nil
	}
	return &l.list
}

type allowFlags struct {
	servers, repos csvFlag
	slots          int
	hours          string
}

func (a App) allowFlags(name string) (*flag.FlagSet, *allowFlags) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	f := &allowFlags{slots: -1}
	fs.Var(&f.servers, "servers", "the servers it serves: a,b, all or none")
	fs.Var(&f.repos, "repos", "the repos it may build: a,b or none")
	fs.IntVar(&f.slots, "slots", -1, "how many tickets it may build at once")
	fs.StringVar(&f.hours, "hours", "", `when it may build, such as "Mon-Fri 09:00-18:00", within the hours it offered`)
	return fs, f
}

func (f *allowFlags) slotsPtr() *int {
	if f.slots < 0 {
		return nil
	}
	return &f.slots
}

func (f *allowFlags) hoursPtr(fs *flag.FlagSet) *string {
	given := false
	fs.Visit(func(fl *flag.Flag) { given = given || fl.Name == "hours" })
	if !given {
		return nil
	}
	return &f.hours
}

func (a App) parseAllow(sub string, args []string, by string) (apiCall, error) {
	fs, f := a.allowFlags("afm worker " + sub)
	name, err := a.named(fs, args)
	if err != nil {
		return nil, err
	}
	if sub == "approve" {
		req := api.WorkerApprove{Servers: f.servers.ptr(), Slots: f.slotsPtr(), Repos: f.repos.ptr(), Hours: f.hoursPtr(fs), By: by}
		return func(ctx context.Context, c *api.Client, w io.Writer) error {
			m, err := c.ApproveWorker(ctx, name, req)
			if err != nil {
				return err //nolint:wrapcheck // the server says why, such as asking more than it offered
			}
			return say(w, "Approved %s: %s. It collects its key on its next call.\n", m.Name, allowed(m))
		}, nil
	}
	req := api.WorkerChange{Servers: f.servers.ptr(), Slots: f.slotsPtr(), Repos: f.repos.ptr(), Hours: f.hoursPtr(fs), By: by}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		m, err := c.ChangeWorker(ctx, name, req)
		if err != nil {
			return err //nolint:wrapcheck // as above
		}
		return say(w, "Changed %s: %s.\n", m.Name, allowed(m))
	}, nil
}

func (a App) parseEnd(sub string, args []string, by string) (apiCall, error) {
	fs := flag.NewFlagSet("afm worker "+sub, flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	why := fs.String("why", "", "why, for the record and the machine")
	name, err := a.named(fs, args)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		if sub == "decline" {
			if _, err := c.DeclineWorker(ctx, name, api.WorkerDecline{Why: *why, By: by}); err != nil {
				return err //nolint:wrapcheck // the server says why
			}
			return say(w, "Declined %s. It can join again only by a new link.\n", name)
		}
		if _, err := c.RemoveWorker(ctx, name, api.WorkerRemove{Why: *why, By: by}); err != nil {
			return err //nolint:wrapcheck // as above
		}
		return say(w, "Removed %s: its key is refused from its next call, and its tickets are back with the conductor.\n", name)
	}, nil
}

func (a App) parseLink(args []string, by string) (apiCall, error) {
	fs := flag.NewFlagSet("afm worker link", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	fresh := fs.Bool("new", false, "make a new link, turning the last one off")
	off := fs.Bool("off", false, "turn the link off")
	hours := fs.Int("hours", 0, "how many hours a new link lasts (a setting)")
	if err := fs.Parse(args); err != nil {
		return nil, errUsage
	}
	if fs.NArg() > 0 || (*fresh && *off) {
		fmt.Fprintln(a.Stderr, "afm worker link: usage: afm worker link [--new] [--off] [--hours N]")
		return nil, errUsage
	}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		var l api.JoinLinkView
		var err error
		switch {
		case *fresh:
			l, err = c.MakeJoinLink(ctx, *hours, by)
		case *off:
			l, err = c.TurnOffJoinLink(ctx, by)
		case *hours != 0:
			l, err = c.SetJoinLinkHours(ctx, *hours, by)
		default:
			l, err = c.JoinLink(ctx)
		}
		if err != nil {
			return err //nolint:wrapcheck // the server says why
		}
		return writeJoinLink(w, l)
	}, nil
}

func writeJoinLink(w io.Writer, l api.JoinLinkView) error {
	var b strings.Builder
	switch l.State {
	case api.LinkOn:
		fmt.Fprintf(&b, "%s\n\nOn: one use, until %s. A machine joins with afm worker join '<link>'.\n", l.Link, l.ExpiresAt.Local().Format(time.RFC1123))
	case api.LinkNone:
		b.WriteString("No join link yet: make one with afm worker link --new.\n")
	case api.LinkUsed:
		fmt.Fprintf(&b, "The join link was used by %s. Make a new one with afm worker link --new.\n", l.UsedBy)
	case api.LinkOff:
		fmt.Fprintf(&b, "The join link is off (by %s). Make a new one with afm worker link --new.\n", l.OffBy)
	case api.LinkExpired:
		fmt.Fprintf(&b, "The join link expired at %s. Make a new one with afm worker link --new.\n", l.ExpiresAt.Local().Format(time.RFC1123))
	}
	fmt.Fprintf(&b, "Conductor fingerprint %s. New links last %d hours.\n", l.Fingerprint, l.Hours)
	return say(w, "%s", b.String())
}

func allowed(m api.WorkerMachine) string {
	return fmt.Sprintf("servers %s, %d slots, repos %s, hours %q", listOrNone(m.Servers), m.SlotsAllowed, listOrNone(m.ReposAllowed), m.HoursAllowed)
}

func listOrNone(l []string) string {
	if len(l) == 0 {
		return "none"
	}
	if slices.Equal(l, []string{"*"}) {
		return "all"
	}
	return strings.Join(l, ",")
}

func writeWorkers(w io.Writer, ms []api.WorkerMachine) error {
	if len(ms) == 0 {
		return say(w, "No machines have joined or asked to.\n")
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tSTATE\tOWNER\tSERVERS\tSLOTS\tREPOS")
	for _, m := range ms {
		slots := fmt.Sprintf("%d of %d", m.SlotsAllowed, m.SlotsOffered)
		repos := listOrNone(m.ReposAllowed)
		if m.State == "asked" && m.Recommendation != nil {
			slots = fmt.Sprintf("offers %d, afm proposes %d", m.SlotsOffered, m.Recommendation.Slots)
			repos = "proposed " + listOrNone(m.Recommendation.Repos)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", m.Name, m.State, m.Owner, listOrNone(m.Servers), slots, repos)
	}
	if err := tw.Flush(); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	return nil
}
