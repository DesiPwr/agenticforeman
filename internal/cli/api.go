package cli

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// apiCall is one operator command, parsed and ready: a single call on the
// API, whose answer it writes to w.
type apiCall func(ctx context.Context, c *api.Client, w io.Writer) error

// apiCommand parses an operator command, then makes its call. A command
// line that does not parse connects to nothing.
// server is a server named before the command, as in afm --server team
// status; --server among args names one too.
func (a App) apiCommand(ctx context.Context, server, name string, args []string) int {
	flagged, args, err := takeServer(args)
	if err == nil && name == "ui" {
		flagged, args, err = uiServer(flagged, args)
	}
	if err != nil {
		fmt.Fprintf(a.Stderr, "afm %s: %v\n", name, err)
		return exitUsage
	}
	if flagged != "" && server != "" && flagged != server {
		fmt.Fprintf(a.Stderr, "afm %s: server named twice: %s and %s\n", name, server, flagged)
		return exitUsage
	}
	call, err := a.parseAPI(name, args)
	if err != nil {
		return exitUsage
	}
	if a.Connect == nil {
		fmt.Fprintf(a.Stderr, "afm %s: no API to call\n", name)
		return exitFailed
	}
	c, err := a.Connect(cmp.Or(flagged, server))
	if err == nil {
		err = call(ctx, c, a.Stdout)
	}
	// A command line found wrong only once the server was asked has said
	// why already.
	if errors.Is(err, errUsage) {
		return exitUsage
	}
	if err != nil {
		fmt.Fprintf(a.Stderr, "afm %s: %v\n", name, err)
		return exitFailed
	}
	return exitOK
}

func (a App) parseAPI(name string, args []string) (apiCall, error) {
	switch name {
	case "plan":
		if len(args) > 0 && args[0] == "overlap" {
			return a.parsePlanOverlap(args[1:])
		}
		if len(args) > 0 && args[0] == "contract-wait" {
			return a.parsePlanContractWait(args[1:])
		}
		return a.parsePlan(args)
	case "run":
		return a.parseRunCommand(args)
	case "start":
		return a.parseStart(args)
	case "status":
		return a.parseStatus(args)
	case "report":
		return a.parseReport(args)
	case "approval":
		return a.parseApproval(args)
	case "merge":
		return a.parseMerge(args)
	case "resume":
		return a.parseResume(args)
	case "rework":
		return a.parseRework(args)
	case "hold":
		return a.parseHold(args)
	case "drop":
		return a.parseDrop(args)
	case "repair":
		return a.parseRepair(args)
	case "first":
		return a.parseFirst(args)
	case "decide":
		return a.parseDecide(args)
	case "say":
		return a.parseSay(args)
	case "reply":
		return a.parseReply(args)
	case "watch":
		return a.parseWatch(args)
	case "gc":
		return a.parseGC(args)
	case "top":
		return a.parseTop(args)
	case "project":
		return a.parseProject(args)
	case "logs":
		return a.parseLogs(args)
	case "ui":
		return a.parseUI(args)
	case "timeline":
		return a.parseTimeline(args)
	case "stack":
		return a.parseStack(args)
	case "intake":
		return a.parseIntake(args)
	case "epic":
		return a.parseEpic(args)
	case "worker":
		return a.parseWorker(args)
	case "usage-limit":
		return a.parseUsageLimit(args)
	case "inbox":
		if len(args) > 0 && args[0] == "dismiss" {
			return a.parseDismiss(args[1:])
		}
		if len(args) > 0 && (args[0] == "made" || args[0] == "retry") {
			return a.parseCriteriaEdit(args[0], args[1:])
		}
		return a.parseInbox(args)
	}
	return a.parseRunOnly(name, args)
}

// parseDismiss reads `afm inbox dismiss <id> "<reason>"`, which takes a
// held or stalled ticket's item out of the inbox. Who asks is $USER, or
// operator.
func (a App) parseDismiss(args []string) (apiCall, error) {
	if len(args) != 2 || strings.TrimSpace(args[1]) == "" {
		fmt.Fprintln(a.Stderr, `afm inbox dismiss: usage: afm inbox dismiss <id> "<reason>"; afm inbox lists the ids`)
		return nil, errUsage
	}
	id, o := args[0], api.DismissOptions{Reason: args[1], By: cmp.Or(a.getenv("USER"), "operator")}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		res, err := c.DismissInbox(ctx, id, o)
		if err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		return say(w, "Dismissed %s of run %d from the inbox: %s\n", res.Ticket, res.RunID, res.Reason)
	}, nil
}

// parseCriteriaEdit reads `afm inbox made <id>` and `afm inbox retry <id>`:
// mark a pending criteria edit made, or have afm try it again.
func (a App) parseCriteriaEdit(verb string, args []string) (apiCall, error) {
	var id int64
	if len(args) == 1 {
		id, _ = strconv.ParseInt(args[0], 10, 64)
	}
	if id <= 0 {
		fmt.Fprintf(a.Stderr, "afm inbox %s: usage: afm inbox %s <id>; afm inbox lists the ids\n", verb, verb)
		return nil, errUsage
	}
	by := cmp.Or(a.getenv("USER"), "operator")
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		call, did := c.MarkCriteriaEditMade, "Criteria edit %d of %s is marked made.\n"
		if verb == "retry" {
			call, did = c.RetryCriteriaEdit, "Criteria edit %d: %s's criteria are edited.\n"
		}
		res, err := call(ctx, id, by)
		if err != nil {
			return err //nolint:wrapcheck // the server's error says why
		}
		return say(w, did, res.ID, res.Ticket)
	}, nil
}

// flags is a command's flag set with the --run flag every operator command
// but start and gc has.
func (a App) flags(name string) (*flag.FlagSet, *string) {
	fs := flag.NewFlagSet("afm "+name, flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	run := fs.String("run", "latest", "the run: its ID, or latest")
	return fs, run
}

// parse reads args into fs and the run, wanting exactly n arguments after
// the flags, which it returns.
func (a App) parse(fs *flag.FlagSet, run *string, args []string, n int, what string) (api.RunRef, []string, error) {
	if err := fs.Parse(args); err != nil {
		return 0, nil, errUsage
	}
	if fs.NArg() != n {
		fmt.Fprintf(a.Stderr, "%s: want %s\n", fs.Name(), what)
		return 0, nil, errUsage
	}
	ref, err := api.ParseRunRef(*run)
	if err != nil {
		fmt.Fprintf(a.Stderr, "%s: %v\n", fs.Name(), err)
		return 0, nil, errUsage
	}
	return ref, fs.Args(), nil
}

// runCall is the call of `afm run` or `afm start` (name) for args, made by
// call with the options they give, a kept project's as withKept finds it.
func (a App) runCall(name string, args []string, call func(RunOptions) apiCall) (apiCall, error) {
	parse := func(args []string, stderr io.Writer) (RunOptions, error) { return a.runOptions(name, args, stderr) }
	return withKept(a, args, parse, func(o RunOptions) named { return named{o.ProjectName, o.GitHubRepo, o.Repo} }, call)
}

// runOptions reads the flags `afm run` and `afm start` share, flag errors
// said on stderr.
func (a App) runOptions(name string, args []string, stderr io.Writer) (RunOptions, error) {
	o, err := parseRun(name, args, stderr)
	if err != nil {
		return RunOptions{}, err
	}
	o.Version = a.Version
	// The server runs elsewhere, so paths given here are made absolute
	// against this directory before they go.
	if o.Repo, err = absolute(o.Repo); err != nil {
		return RunOptions{}, err
	}
	if o.Worktrees, err = absolute(o.Worktrees); err != nil {
		return RunOptions{}, err
	}
	return o, nil
}

// parseRunCommand reads `afm run`: start the run on the server, then follow
// its events here until it ends. Interrupting asks the server to stop the
// run, then waits for it to end cleanly, as a run in this process would.
func (a App) parseRunCommand(args []string) (apiCall, error) {
	if continues(args) {
		return a.parseContinue(args)
	}
	return a.runCall("afm run", args, func(o RunOptions) apiCall {
		return func(ctx context.Context, c *api.Client, w io.Writer) error {
			r, err := c.StartRun(ctx, o)
			if err != nil {
				return err //nolint:wrapcheck // the client's errors name the call
			}
			started := "Started run %d for %s"
			if r.Following {
				started = "Run %d for %s had started already, as approving its plan starts it"
			}
			if err := say(w, started+"; following it here (Ctrl-C stops it).\n", r.ID, runFor(r)); err != nil {
				return err
			}
			return followToEnd(ctx, c, r, w)
		}
	})
}

// continues reports whether afm run's arguments ask to continue a run.
func continues(args []string) bool {
	for _, arg := range args {
		name, _, _ := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if strings.HasPrefix(arg, "-") && name == "continue" {
			return true
		}
	}
	return false
}

// parseContinue reads `afm run --continue <run>`: continue a stopped run
// on the server with the options it started with, then follow it here as
// afm run does. It takes no other flag, as the run keeps its own, but its
// capacity flags, which replace the run's, and --ticket: each
// named ticket is added to the run by hand first, and a running
// run takes them at its next poll, with no continue.
func (a App) parseContinue(args []string) (apiCall, error) {
	fs := flag.NewFlagSet("afm run", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	id := fs.Int64("continue", 0, "a stopped run to continue where it was, with the options it started with")
	tickets := &listFlag{}
	fs.Var(tickets, "ticket", "a ticket to add to the run by hand, such as one outside its epic; repeat for more")
	firsts := &listFlag{}
	fs.Var(firsts, "first", "a ticket to add to the run, or one in it, marked first: it takes the next free builder ahead of the rest; repeat for more")
	capacity := continueFlags(fs)
	if err := fs.Parse(args); err != nil {
		return nil, errUsage
	}
	keys, err := api.CleanTickets(tickets.values)
	first, firstErr := api.CleanTickets(firsts.values)
	if fs.NArg() != 0 || *id <= 0 || err != nil || firstErr != nil {
		fmt.Fprintln(a.Stderr, "afm run: --continue takes a run's ID, any --ticket and --first keys to add to it, its capacity flags, and no other flag or argument")
		return nil, errUsage
	}
	if err := capacity().Validate(); err != nil {
		fmt.Fprintf(a.Stderr, "afm run: %v\n", err)
		return nil, errUsage
	}
	return continueCall(api.RunRef(*id), runAdds{keys: keys, first: first}, cmp.Or(a.getenv("USER"), "operator"), capacity()), nil
}

// runAdds are the tickets afm run --continue adds to a run by hand: keys
// as they are, and first marked first.
type runAdds struct{ keys, first []string }

// continueCall adds tickets to run by hand, if any, and continues it with
// capacity unless it is running, which takes them at its next poll.
func continueCall(run api.RunRef, adds runAdds, by string, capacity api.ContinueOptions) apiCall {
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		running := false
		for _, o := range []api.AddTicketsOptions{{Tickets: adds.keys, By: by}, {Tickets: adds.first, By: by, First: true}} {
			took, err := addToRun(ctx, c, run, o, w)
			if err != nil {
				return err
			}
			running = running || took
		}
		if running {
			return nil
		}
		r, err := c.ContinueRun(ctx, run, capacity)
		if err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		if err := say(w, "Continued run %d for %s; following it here (Ctrl-C stops it).\n", r.ID, runFor(r)); err != nil {
			return err
		}
		return followToEnd(ctx, c, r, w)
	}
}

// addToRun adds o's tickets to run by hand, if any, and reports whether the
// run is running, which takes them at its next poll with no continue,
// saying so to w.
func addToRun(ctx context.Context, c *api.Client, run api.RunRef, o api.AddTicketsOptions, w io.Writer) (bool, error) {
	if len(o.Tickets) == 0 {
		return false, nil
	}
	r, err := c.AddRunTickets(ctx, run, o)
	if err != nil || r.State != "running" {
		return false, err //nolint:wrapcheck // the client's errors name the call
	}
	added := "Added %s to run %d: each joins at its next poll, or afm status --run %d --tickets says why it cannot.\n"
	if o.First {
		added = "Added %s to run %d, first: each takes the next free builder ahead of the rest once it joins at its next poll, " +
			"or afm status --run %d --tickets says why it cannot.\n"
	}
	return true, say(w, added, strings.Join(o.Tickets, ", "), r.ID, r.ID)
}

// continueFlags adds afm run --continue's capacity flags to fs. Once fs is
// parsed, the returned func gives those given, each sent even at zero, so a
// continue can set one back to its default.
func continueFlags(fs *flag.FlagSet) func() api.ContinueOptions {
	var all RunOptions
	fs.IntVar(&all.Builders, "builders", 0, "most tickets to build at once (0: the pack's, else 4)")
	fs.IntVar(&all.MaxSandbox, "max-sandbox", 0, "live ticket sandboxes allowed at once (0: 4)")
	fs.Float64Var(&all.LoadCap, "load-cap", 0, "5-minute load average at which no new ticket starts (0: the number of CPUs)")
	fs.IntVar(&all.MemoryFloorMB, "memory-floor-mb", 0, "MiB of memory that must stay available after a new sandbox starts (0: 1024)")
	fs.Float64Var(&all.CPUIdleFloor, "cpu-idle-floor", 0, cpuIdleFloorUsage)
	return func() api.ContinueOptions { return givenCapacity(fs, &all) }
}

func givenCapacity(fs *flag.FlagSet, all *RunOptions) api.ContinueOptions {
	var c api.ContinueOptions
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "builders":
			c.Builders = &all.Builders
		case "max-sandbox":
			c.MaxSandbox = &all.MaxSandbox
		case "load-cap":
			c.LoadCap = &all.LoadCap
		case "memory-floor-mb":
			c.MemoryFloorMB = &all.MemoryFloorMB
		case "cpu-idle-floor":
			c.CPUIdleFloor = &all.CPUIdleFloor
		}
	})
	return c
}

// followToEnd follows run r here until it ends, from the events after
// r.FromEvent, stopping it cleanly when ctx is interrupted, and returns an
// error unless it finished. A continued run's end before it was continued
// is not its end.
func followToEnd(ctx context.Context, c *api.Client, r api.Run, w io.Writer) error {
	end, err := follow(ctx, c, r.ID, r.FromEvent, w)
	if ctx.Err() != nil {
		end, err = stopAndWait(context.WithoutCancel(ctx), c, r, w)
	}
	if err != nil {
		return err
	}
	if end != "finished" {
		return fmt.Errorf("run %d %s", r.ID, end)
	}
	return say(w, "Run %d finished.\n", r.ID)
}

// stopAndWait asks the server to stop a run and follows it until it ends.
// ctx must outlive the interrupt that led here.
func stopAndWait(ctx context.Context, c *api.Client, r api.Run, w io.Writer) (string, error) {
	if _, err := c.StopRun(ctx, api.RunRef(r.ID)); err != nil {
		return "", err //nolint:wrapcheck // the client's errors name the call
	}
	if err := say(w, "Stopping run %d.\n", r.ID); err != nil {
		return "", err
	}
	return follow(ctx, c, r.ID, r.FromEvent, w)
}

// runEnded carries a run's end event out of Watch.
type runEnded struct{ body string }

func (e runEnded) Error() string { return "run ended: " + e.body }

// follow prints a run's events after the event after until its end event,
// and returns that event's body. It returns "" with no error when ctx ends
// first.
func follow(ctx context.Context, c *api.Client, id, after int64, w io.Writer) (string, error) {
	err := c.Watch(ctx, api.RunRef(id), after, func(e api.Event) error {
		if e.Kind == api.EventRunEnded {
			return runEnded{body: e.Body}
		}
		return printEvent(w, e)
	})
	var end runEnded
	if errors.As(err, &end) {
		return end.body, nil
	}
	return "", err //nolint:wrapcheck // as above
}

func printEvent(w io.Writer, e api.Event) error {
	return say(w, "%s  %s  %s  %s\n", e.At.Local().Format(time.TimeOnly), e.Kind, e.Subject, e.Body)
}

func (a App) parseStart(args []string) (apiCall, error) {
	return a.runCall("afm start", args, func(o RunOptions) apiCall {
		return func(ctx context.Context, c *api.Client, w io.Writer) error {
			r, err := c.StartRun(ctx, o)
			if err != nil {
				return err //nolint:wrapcheck // the client's errors name the call
			}
			return say(w, "Started run %d for %s. Follow it with afm watch.\n", r.ID, runFor(r))
		}
	})
}

// runFor names what run r builds: its tracker project, or its tickets
// when they share none.
func runFor(r api.Run) string {
	return cmp.Or(r.Epic, "its tickets")
}

func absolute(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("make %s absolute: %w", path, err)
	}
	return abs, nil
}

func (a App) parseStatus(args []string) (apiCall, error) {
	fs, run := a.flags("status")
	tickets := fs.Bool("tickets", false, "list the run's tickets only")
	epic := fs.String("epic", "", "say what afm does on this epic now and what comes next, instead of a run's status")
	ref, _, err := a.parse(fs, run, args, 0, "no arguments")
	if err != nil {
		return nil, err
	}
	if *epic != "" {
		return func(ctx context.Context, c *api.Client, w io.Writer) error { return epicStatus(ctx, c, *epic, w) }, nil
	}
	if *tickets {
		return func(ctx context.Context, c *api.Client, w io.Writer) error { return ticketList(ctx, c, ref, w) }, nil
	}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		st, err := c.RunStatus(ctx, ref)
		if err != nil {
			return err //nolint:wrapcheck // as above
		}
		return say(w, "%s", st.Text)
	}, nil
}

func ticketList(ctx context.Context, c *api.Client, ref api.RunRef, w io.Writer) error {
	ts, err := c.Tickets(ctx, ref)
	if err != nil {
		return err //nolint:wrapcheck // the client's errors name the call
	}
	if len(ts) == 0 {
		return say(w, "No tickets.\n")
	}
	for _, t := range ts {
		if err := say(w, "%s  %s  %s\n", t.Key, t.State, prRef(t.PR)); err != nil {
			return err
		}
	}
	return nil
}

func prRef(n int) string {
	if n == 0 {
		return "-"
	}
	return fmt.Sprintf("#%d", n)
}

// parseRunOnly reads the commands that take only --run.
func (a App) parseRunOnly(name string, args []string) (apiCall, error) {
	fs, run := a.flags(name)
	ref, _, err := a.parse(fs, run, args, 0, "no arguments")
	if err != nil {
		return nil, err
	}
	switch name {
	case "stop":
		return func(ctx context.Context, c *api.Client, w io.Writer) error {
			r, err := c.StopRun(ctx, ref)
			if err != nil {
				return err //nolint:wrapcheck // as above
			}
			return say(w, "Run %d is %s.\n", r.ID, r.State)
		}, nil
	case "inbox":
		return func(ctx context.Context, c *api.Client, w io.Writer) error { return inbox(ctx, c, ref, w) }, nil
	default: // questions
		return func(ctx context.Context, c *api.Client, w io.Writer) error { return questions(ctx, c, ref, w) }, nil
	}
}

// parseReport reads afm report, which prints the run's morning report for
// the terminal, or with --markdown as a page to paste into a chat. With
// --week it sums up every run that ended in the last seven days instead,
// and with --epic it gives the performance of every run of an epic.
func (a App) parseReport(args []string) (apiCall, error) {
	fs, run := a.flags("report")
	markdown := fs.Bool("markdown", false, "write the report as a Markdown page")
	weekly := fs.Bool("week", false, "sum up every run that ended in the last seven days")
	epic := fs.String("epic", "", "the performance of every run of this epic")
	ref, _, err := a.parse(fs, run, args, 0, "no arguments")
	if err != nil {
		return nil, err
	}
	if *weekly && *epic != "" {
		fmt.Fprintf(a.Stderr, "%s: give --week or --epic, not both\n", fs.Name())
		return nil, errUsage
	}
	if *weekly {
		return a.weekReport(fs, *markdown)
	}
	if *epic != "" {
		return a.epicPerformance(fs, *epic, *markdown)
	}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		r, err := c.Report(ctx, ref)
		if err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		if *markdown {
			return say(w, "%s", r.Markdown)
		}
		return say(w, "%s", r.Text)
	}, nil
}

// weekReport is afm report --week. A week spans runs, so naming one with
// --run is refused rather than ignored.
func (a App) weekReport(fs *flag.FlagSet, markdown bool) (apiCall, error) {
	var named bool
	fs.Visit(func(f *flag.Flag) { named = named || f.Name == "run" })
	if named {
		fmt.Fprintf(a.Stderr, "%s: --week covers every run of the week; leave out --run\n", fs.Name())
		return nil, errUsage
	}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		r, err := c.WeekReport(ctx)
		if err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		if markdown {
			return say(w, "%s", r.Markdown)
		}
		return say(w, "%s", r.Text)
	}, nil
}

// epicPerformance is afm report --epic. An epic spans runs, so naming one
// with --run is refused rather than ignored.
func (a App) epicPerformance(fs *flag.FlagSet, epic string, markdown bool) (apiCall, error) {
	var named bool
	fs.Visit(func(f *flag.Flag) { named = named || f.Name == "run" })
	if named {
		fmt.Fprintf(a.Stderr, "%s: --epic covers every run of the epic; leave out --run\n", fs.Name())
		return nil, errUsage
	}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		r, err := c.EpicPerformance(ctx, epic)
		if err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		if markdown {
			return say(w, "%s", r.Markdown)
		}
		return say(w, "%s", r.Text)
	}, nil
}

// inbox prints, with no run named, the operator feed of every server, in
// its order, as the UI's Needs you shows it; a server too old to
// have one, or a run named, prints that run's inbox.
func inbox(ctx context.Context, c *api.Client, ref api.RunRef, w io.Writer) error {
	if ref == api.Latest {
		err := feedInbox(ctx, c, w)
		if !errors.Is(err, api.ErrNotFound) {
			return err
		}
	}
	items, err := c.Inbox(ctx, ref)
	if err != nil {
		return err //nolint:wrapcheck // as above
	}
	if len(items) == 0 {
		return say(w, "Nothing needs you.\n")
	}
	for _, it := range items {
		line := fmt.Sprintf("%s  %s  %s", it.Kind, it.Subject, it.Text)
		if it.ID != "" {
			line += fmt.Sprintf("  (dismiss with afm inbox dismiss %s \"<reason>\")", it.ID)
		}
		if it.Message != 0 {
			line += fmt.Sprintf("  (reply with afm reply --run %d %d \"<text>\")", it.RunID, it.Message)
		}
		if err := say(w, "%s\n", line); err != nil {
			return err
		}
	}
	return nil
}

// feedInbox prints the operator feed and then each server's switches the
// operator's Claude session acts on; ErrNotFound means the server has no feed.
func feedInbox(ctx context.Context, c *api.Client, w io.Writer) error {
	f, err := c.Feed(ctx, false)
	if err != nil {
		return err //nolint:wrapcheck // the client's errors name the call
	}
	ss, err := readSwitches(ctx, c)
	if err != nil {
		return err
	}
	if err := printFeed(w, f); err != nil {
		return err
	}
	return printSwitches(w, ss)
}

func questions(ctx context.Context, c *api.Client, ref api.RunRef, w io.Writer) error {
	qs, err := c.Questions(ctx, ref)
	if err != nil {
		return err //nolint:wrapcheck // as above
	}
	if len(qs) == 0 {
		return say(w, "No questions.\n")
	}
	for _, q := range qs {
		if err := say(w, "#%d %s to %s (%s): %s\n", q.ID, q.From, q.To, q.State, q.Body); err != nil {
			return err
		}
	}
	return nil
}

func (a App) parseApproval(args []string) (apiCall, error) {
	if len(args) == 0 || args[0] != "request" {
		fmt.Fprintln(a.Stderr, "afm approval: usage: afm approval request <ticket> --reviewer <user>")
		return nil, errUsage
	}
	fs, run := a.flags("approval request")
	reviewer := fs.String("reviewer", "", "the person asked to approve (required)")
	ref, rest, err := a.parse(fs, run, interspersed(args[1:]), 1, "one ticket")
	if err != nil {
		return nil, err
	}
	if *reviewer == "" {
		fmt.Fprintln(a.Stderr, "afm approval request: --reviewer is required")
		return nil, errUsage
	}
	key := rest[0]
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		if err := c.RequestApproval(ctx, ref, key, *reviewer); err != nil {
			return err //nolint:wrapcheck // as above
		}
		return say(w, "Asked %s to approve %s's pull request.\n", *reviewer, key)
	}, nil
}

// parseResume reads `afm resume <key> ["<note>"]`. With no --run, the run
// is the newest one with the ticket. Who asks is $USER, or operator.
func (a App) parseResume(args []string) (apiCall, error) {
	fs, run := a.flags("resume")
	confirm := fs.Bool("confirm", false, "resume a ticket that still waits for another ticket or a person")
	replan := fs.Bool("replan", false, "wait for a new plan instead of building it again on its approved plan")
	yes := fs.Bool("yes", false, "confirm changed builder patterns without asking")
	checks, allow := &listFlag{}, &listFlag{}
	fs.Var(checks, "check", "a check command for the rerun, replacing the plan's; repeat for more")
	fs.Var(allow, "builder-allow", "a tool pattern builders may use in the rerun, replacing the plan's; repeat for more")
	on := fs.String("on", "", "pin the ticket to this machine, a worker's name or conductor, which then builds every turn of it; any removes the pin")
	if err := fs.Parse(boolsFirst(args, "confirm", "replan", "yes")); err != nil {
		return nil, errUsage
	}
	if fs.NArg() < 1 || fs.NArg() > 2 {
		fmt.Fprintln(a.Stderr, `afm resume: usage: afm resume <ticket> ["<note for its builder>"]`)
		return nil, errUsage
	}
	ref, err := api.ParseRunRef(*run)
	if err != nil {
		fmt.Fprintf(a.Stderr, "afm resume: %v\n", err)
		return nil, errUsage
	}
	o := api.ResumeOptions{Note: fs.Arg(1), By: cmp.Or(a.getenv("USER"), "operator"), Confirm: *confirm, Replan: *replan,
		Checks: checks.values, BuilderAllow: allow.values, On: *on}
	return resumeCall(ref, fs.Arg(0), o, a.confirmer(*yes)), nil
}

// boolsFirst is args with the flags named, which take no value, first:
// interspersed takes every flag to have a value.
func boolsFirst(args []string, names ...string) []string {
	var first, rest []string
	for _, arg := range args {
		if name := strings.TrimLeft(arg, "-"); arg != name && slices.Contains(names, name) {
			first = append(first, arg)
			continue
		}
		rest = append(rest, arg)
	}
	return append(first, interspersed(rest)...)
}

// resumeCall resumes key. Builder patterns other than the plan's are
// refused by the server, naming the change; the person sees it and is
// asked before the resume is sent again with them confirmed.
func resumeCall(ref api.RunRef, key string, o api.ResumeOptions, ask func(io.Writer, string) (bool, error)) apiCall {
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		res, err := c.Resume(ctx, ref, key, o)
		if errors.Is(err, api.ErrConflict) && len(o.BuilderAllow) > 0 && strings.Contains(err.Error(), "builder patterns") {
			if err := say(w, "%s\n", err); err != nil {
				return err
			}
			if ok, err := ask(w, "Resume "+key+" with these builder patterns?"); err != nil || !ok {
				return notResumed(w, err)
			}
			o.ConfirmPatterns = true
			res, err = c.Resume(ctx, ref, key, o)
		}
		if err != nil {
			return err //nolint:wrapcheck // the server's error says what it waits for and to pass --confirm
		}
		return say(w, "%s\n", resumedText(res))
	}
}

func notResumed(w io.Writer, err error) error {
	if err != nil {
		return err
	}
	return say(w, "Not resumed.\n")
}

// resumedText says what a resume did: the run it started on the approved
// plan, or what builds the ticket next, and for a stuck draft what afm
// does with it.
func resumedText(res api.ResumeResult) string {
	// A ticket neither held nor stalled is only pinned.
	if res.Pinned != "" && res.Status == "" && res.Rerun == 0 && res.Replan == "" && res.Placed == "" {
		return res.Pinned + "."
	}
	text := resumedNext(res)
	if res.Next != "" {
		text += " Afm took it as " + res.Next + "."
	}
	if res.Waived != "" {
		text += " " + res.Waived
	}
	if res.Answered != "" {
		text += " " + res.Answered
	}
	if res.Pinned != "" {
		text += " " + res.Pinned + "."
	}
	return text
}

func resumedNext(res api.ResumeResult) string {
	if res.Placed != "" {
		return fmt.Sprintf("Resumed %s: %s.", res.Ticket, res.Placed)
	}
	if res.Rerun != 0 {
		return fmt.Sprintf("Resumed %s: afm started run %d to build it again on run %d's approved plan, with your note.", res.Ticket, res.Rerun, res.RunID)
	}
	if res.Replan != "" {
		return fmt.Sprintf("Resumed %s: it is back in %s and waits for the next plan, since %s.", res.Ticket, res.Status, res.Replan)
	}
	next := "a new builder starts from its kept work"
	if res.Session != "" {
		next = "the next run resumes session " + res.Session
	}
	return fmt.Sprintf("Resumed %s: it is back in %s, and %s with your note.", res.Ticket, res.Status, next)
}

// parseRework reads `afm rework <key> "<note>"`. With no --run, the run is
// the newest one with the ticket. Who asks is $USER, or operator.
func (a App) parseRework(args []string) (apiCall, error) {
	fs, run := a.flags("rework")
	if err := fs.Parse(interspersed(args)); err != nil {
		return nil, errUsage
	}
	if fs.NArg() != 2 || strings.TrimSpace(fs.Arg(1)) == "" {
		fmt.Fprintln(a.Stderr, `afm rework: usage: afm rework <ticket> "<note for its builder>" [--run <id>]`)
		return nil, errUsage
	}
	ref, err := api.ParseRunRef(*run)
	if err != nil {
		fmt.Fprintf(a.Stderr, "afm rework: %v\n", err)
		return nil, errUsage
	}
	o := api.ReworkOptions{Note: fs.Arg(1), By: cmp.Or(a.getenv("USER"), "operator")}
	key := fs.Arg(0)
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		res, err := c.Rework(ctx, ref, key, o)
		if err != nil {
			return err //nolint:wrapcheck // the server's error says why, such as a merged pull request
		}
		if res.Round > res.Rounds {
			return say(w, "Sent %s back: pull request #%d in run %d already had %d rounds of changes, so afm holds it for a person with your note.\n",
				res.Ticket, res.PR, res.RunID, res.Rounds)
		}
		return say(w, "Sent %s back to its builder: pull request #%d in run %d gets round %d of %d with your note at the run's next poll.\n",
			res.Ticket, res.PR, res.RunID, res.Round, res.Rounds)
	}, nil
}

// parseHold reads `afm hold <key> "<reason>"`: hold a queued or building
// ticket in a running run without stopping the run. With no
// --run, the run is the running one where the ticket is queued, building
// or stalled, else the newest one with it. Who asks is $USER,
// or operator.
func (a App) parseHold(args []string) (apiCall, error) {
	fs, run := a.flags("hold")
	if err := fs.Parse(interspersed(args)); err != nil {
		return nil, errUsage
	}
	if fs.NArg() != 2 || strings.TrimSpace(fs.Arg(1)) == "" {
		fmt.Fprintln(a.Stderr, `afm hold: usage: afm hold <ticket> "<reason>" [--run <id>]`)
		return nil, errUsage
	}
	ref, err := api.ParseRunRef(*run)
	if err != nil {
		fmt.Fprintf(a.Stderr, "afm hold: %v\n", err)
		return nil, errUsage
	}
	o := api.HoldOptions{Reason: fs.Arg(1), By: cmp.Or(a.getenv("USER"), "operator")}
	key := fs.Arg(0)
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		res, err := c.HoldTicket(ctx, ref, key, o)
		if err != nil {
			return err //nolint:wrapcheck // the server's error says why, such as a ticket already in review
		}
		what := "it does not start"
		if res.Was == "building" {
			what = "the run stops its builder at its next poll, keeps its work and holds it"
		}
		return say(w, "Holding %s in run %d: it was %s; %s. afm resume %s brings it back.\n", res.Ticket, res.RunID, res.Was, what, res.Ticket)
	}, nil
}

func (a App) parseSay(args []string) (apiCall, error) {
	fs, run := a.flags("say")
	queue := fs.Bool("queue", false, "store the message even though the agent is not running in the run")
	if err := fs.Parse(args); err != nil {
		return nil, errUsage
	}
	if fs.NArg() < 2 {
		fmt.Fprintln(a.Stderr, `afm say: usage: afm say [--queue] <agent> "<text>"`)
		return nil, errUsage
	}
	ref, err := api.ParseRunRef(*run)
	if err != nil {
		fmt.Fprintf(a.Stderr, "afm say: %v\n", err)
		return nil, errUsage
	}
	agent, body := fs.Arg(0), strings.Join(fs.Args()[1:], " ")
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		m, err := c.Say(ctx, ref, agent, api.SayOptions{Body: body, Queue: *queue})
		if err != nil {
			return err //nolint:wrapcheck // as above
		}
		return say(w, "Sent message %d to %s.\n", m.ID, m.To)
	}, nil
}

// parseReply reads `afm reply [--run <n>] <message id> "<text>"`, which
// answers a message an agent sent the operator: the text goes to the
// agent and the message leaves the inbox.
func (a App) parseReply(args []string) (apiCall, error) {
	fs, run := a.flags("reply")
	if err := fs.Parse(args); err != nil {
		return nil, errUsage
	}
	body := strings.TrimSpace(strings.Join(fs.Args()[min(1, fs.NArg()):], " "))
	id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
	if fs.NArg() < 2 || body == "" || err != nil || id <= 0 {
		fmt.Fprintln(a.Stderr, `afm reply: usage: afm reply [--run <n>] <message id> "<text>"; afm inbox names the message`)
		return nil, errUsage
	}
	ref, err := api.ParseRunRef(*run)
	if err != nil {
		fmt.Fprintf(a.Stderr, "afm reply: %v\n", err)
		return nil, errUsage
	}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		m, err := c.Reply(ctx, ref, id, api.SayOptions{Body: body})
		if err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		return say(w, "Sent message %d to %s, answering message %d.\n", m.ID, m.To, id)
	}, nil
}

func (a App) parseWatch(args []string) (apiCall, error) {
	fs, run := a.flags("watch")
	after := fs.Int64("after", 0, "start after this event ID (default: the run's first event)")
	ref, _, err := a.parse(fs, run, args, 0, "no arguments")
	if err != nil {
		return nil, err
	}
	if *after < 0 {
		fmt.Fprintln(a.Stderr, "afm watch: --after must not be negative")
		return nil, errUsage
	}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		//nolint:wrapcheck // the client's errors name the call
		return c.Watch(ctx, ref, *after, func(e api.Event) error { return printEvent(w, e) })
	}, nil
}

func (a App) parseGC(args []string) (apiCall, error) {
	fs := flag.NewFlagSet("afm gc", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	var o api.GCOptions
	fs.StringVar(&o.Repo, "repo", ".", "the operator's clone of the repository")
	fs.StringVar(&o.Worktrees, "worktrees", "", "where ticket worktrees go (default ~/.afm/worktrees/<repo>)")
	fs.StringVar(&o.Base, "base", "", "base branch (default: the repo's default branch)")
	fs.StringVar(&o.Remote, "remote", "origin", "git remote")
	fs.DurationVar(&o.Keep, "keep", 7*24*time.Hour, "keep a stalled ticket's worktree this long after it stalled")
	fs.BoolVar(&o.DryRun, "dry-run", false, "list what would be removed, and remove nothing")
	if err := fs.Parse(args); err != nil {
		return nil, errUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(a.Stderr, "afm gc: unexpected argument %q\n", fs.Arg(0))
		return nil, errUsage
	}
	var err error
	if o.Repo, err = absolute(o.Repo); err != nil {
		return nil, err
	}
	if o.Worktrees, err = absolute(o.Worktrees); err != nil {
		return nil, err
	}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		res, err := c.GC(ctx, o)
		if err != nil {
			return err //nolint:wrapcheck // as above
		}
		switch {
		case len(res.Removed) == 0:
			return say(w, "Nothing to clean up.\n")
		case res.DryRun:
			return say(w, "Would remove leftovers of %s.\n", strings.Join(res.Removed, ", "))
		default:
			return say(w, "Removed leftovers of %s.\n", strings.Join(res.Removed, ", "))
		}
	}, nil
}

// interspersed moves flags after the first argument to the front, so
// `afm merge DEV-1 --run 4` reads like `afm merge --run 4 DEV-1`. Every flag
// these commands take has a value.
func interspersed(args []string) []string {
	var flags, rest []string
	for i := 0; i < len(args); i++ {
		if !strings.HasPrefix(args[i], "-") {
			rest = append(rest, args[i])
			continue
		}
		flags = append(flags, args[i])
		if !strings.Contains(args[i], "=") && i+1 < len(args) {
			i++
			flags = append(flags, args[i])
		}
	}
	return append(flags, rest...)
}

func say(w io.Writer, format string, args ...any) error {
	if _, err := fmt.Fprintf(w, format, args...); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	return nil
}

// ServeOptions is what `afm serve` is started with.
type ServeOptions struct {
	Addr      string
	Store     string
	TokenFile string
	Version   string
	Pack      string // the organisation's pack directory; empty for none
	Name      string // what the UI calls this server; empty for the host name
	// Server names an entry in ~/.afm/servers.toml whose addr, store, token
	// file, pack and environment file fill in the flags not given.
	Server string
	// FollowEvery is how often followed documents are read; zero is the
	// default.
	FollowEvery time.Duration
	// PlanAge is how long a plan waits for approval before it is
	// superseded; zero is the default.
	PlanAge time.Duration
	// WorkersAddr is where the server listens for worker machines;
	// empty listens for none.
	WorkersAddr string
	// WorkerTimeout is how long a worker machine may go without checking
	// in before it is marked offline and its work taken back;
	// zero is the default, two minutes.
	WorkerTimeout time.Duration
}

// ServeFunc runs the local API until ctx ends.
type ServeFunc func(ctx context.Context, o ServeOptions) error

func (a App) serveCommand(ctx context.Context, args []string) int {
	o := ServeOptions{Version: a.Version}
	fs := flag.NewFlagSet("afm serve", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	fs.StringVar(&o.Addr, "addr", "", "address to listen on, on this machine only (default "+api.DefaultAddr+")")
	fs.StringVar(&o.Store, "store", "", "afm's records (default ~/.afm/afm.db)")
	fs.StringVar(&o.TokenFile, "token-file", "", "file holding the token callers must send (default ~/.afm/api.token)")
	fs.StringVar(&o.Pack, "pack", "", "an organisation's pack directory, holding pack.toml (default: none, the run's own GitHub issues with the status flags)")
	fs.StringVar(&o.Name, "name", "", "what the web UI calls this server (default the machine's host name)")
	fs.StringVar(&o.Server, "server", "", "start the server named in ~/.afm/servers.toml, with its addr, store, token file, pack and env file")
	fs.DurationVar(&o.FollowEvery, "follow-every", 0, "how often to read followed documents' repositories (default 30m)")
	fs.DurationVar(&o.PlanAge, "plan-age", 0, "how long a plan waits for approval before it is superseded (default 168h)")
	fs.StringVar(&o.WorkersAddr, "workers-addr", "", "address to listen on for worker machines, such as :7443 for every network this machine is on (default: none)")
	fs.DurationVar(&o.WorkerTimeout, "worker-timeout", 0, "how long a worker machine may go without checking in before its work is taken back (default 2m)")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	bad := ""
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "follow-every" && o.FollowEvery <= 0 || f.Name == "plan-age" && o.PlanAge <= 0 || f.Name == "worker-timeout" && o.WorkerTimeout <= 0 {
			bad = f.Name
		}
	})
	if bad != "" {
		fmt.Fprintf(a.Stderr, "afm serve: --%s must be above zero\n", bad)
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(a.Stderr, "afm serve: unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	if err := a.ServeFn(ctx, o); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintf(a.Stderr, "afm serve: %v\n", err)
		return exitFailed
	}
	return exitOK
}
