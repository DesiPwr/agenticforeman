package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"strconv"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

const projectUsage = `afm project: usage:
  afm project list
  afm project add <name> --github-repo <owner/name> [--with-repo <owner/name>=<dir>]... [--pack <dir>] [afm run's flags]
  afm project show <name>
  afm project settings <name>
  afm project set <name> <setting>=<value>... [base=<branch>] [check=<command>]... [ci_local_only=<command>]... [test_command.<runner>=<command>]...
  afm project remove <name>
  afm project history <name>`

// parseProject reads `afm project`, each of whose subcommands is one call.
func (a App) parseProject(args []string) (apiCall, error) {
	if len(args) == 0 {
		fmt.Fprintln(a.Stderr, projectUsage)
		return nil, errUsage
	}
	sub, rest := args[0], args[1:]
	if sub == "add" {
		return a.parseProjectAdd(rest)
	}
	need := map[string]int{"list": 0, "show": 1, "settings": 1, "history": 1, "remove": 1}
	n, ok := need[sub]
	switch {
	case sub == "set" && len(rest) >= 2:
		return a.parseProjectSet(rest[0], rest[1:])
	case !ok || len(rest) != n:
		fmt.Fprintln(a.Stderr, projectUsage)
		return nil, errUsage
	}
	switch sub {
	case "list":
		return listProjects, nil
	case "show":
		return func(ctx context.Context, c *api.Client, w io.Writer) error {
			p, err := c.Project(ctx, rest[0])
			if err != nil {
				return err //nolint:wrapcheck // the client's errors name the call
			}
			return writeJSONTo(w, p)
		}, nil
	case "remove":
		return removeProject(rest[0], a.by()), nil
	case "history":
		return func(ctx context.Context, c *api.Client, w io.Writer) error {
			h, err := c.ProjectHistory(ctx, rest[0])
			if err != nil {
				return err //nolint:wrapcheck // the client's errors name the call
			}
			return writeHistory(w, h)
		}, nil
	}
	return projectSettings(rest[0]), nil
}

// projectSettings is afm project settings: the settings, then the checks the
// project names local-only, which are a project field.
func projectSettings(name string) apiCall {
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		s, err := c.ProjectSettings(ctx, name)
		if err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		p, err := c.Project(ctx, name)
		if err != nil {
			return err //nolint:wrapcheck // as above
		}
		if err := writeSettings(w, s); err != nil {
			return err
		}
		if err := say(w, "%-15s %s\n", "ci_local_only", quotedList(p.Options.CILocalOnly)); err != nil {
			return err
		}
		return say(w, "%-15s %s\n", "test_commands", api.NamedList(p.Options.TestCommands))
	}
}

// removeProject is afm project remove: the server removes the project and
// its history, as by.
func removeProject(name, by string) apiCall {
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		if err := c.DeleteProject(ctx, name, by); err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		return say(w, "Removed project %s.\n", name)
	}
}

// parseProjectAdd reads afm run's flags, with their defaults, as the new
// project's options. The tracker's project and team may be left to each run.
func (a App) parseProjectAdd(args []string) (apiCall, error) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		fmt.Fprintln(a.Stderr, projectUsage)
		return nil, errUsage
	}
	name := args[0]
	flags, packDir := withoutPack(args[1:])
	o, rest, err := runFlags("afm project add", flags, a.Stderr, false)
	if err != nil {
		return nil, err
	}
	if err := checkRun(o, rest, false, true); err != nil {
		fmt.Fprintf(a.Stderr, "afm project add: %v\n", err)
		return nil, errUsage
	}
	if o.Repo, err = absolute(o.Repo); err != nil {
		return nil, err
	}
	if o.Worktrees, err = absolute(o.Worktrees); err != nil {
		return nil, err
	}
	if packDir, err = absolute(packDir); err != nil {
		return nil, err
	}
	p := api.Project{Name: name, Pack: packDir, Options: o}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		if _, err := c.CreateProject(ctx, p); err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		return say(w, "Kept project %s. Start a run from it with afm start --use %s --project <epic>.\n", name, name)
	}, nil
}

// withoutPack takes --pack out of args, since it is the project's and not
// one of afm run's flags.
func withoutPack(args []string) ([]string, string) {
	var out []string
	dir := ""
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case (a == "--pack" || a == "-pack") && i+1 < len(args):
			dir = args[i+1]
			i++
		case strings.HasPrefix(a, "--pack=") || strings.HasPrefix(a, "-pack="):
			_, dir, _ = strings.Cut(a, "=")
		default:
			out = append(out, a)
		}
	}
	return out, dir
}

// by is who a change is recorded as: agents call the person at the command
// line the operator, so with no $USER the change is theirs.
func (a App) by() string {
	return cmp.Or(a.getenv("USER"), "operator")
}

// parseProjectSet reads setting=value pairs. A number is sent as one, such
// as 20.5 for load_cap, anything else as text, such as a duration; the
// server says which it refuses and why. check=<command>, repeated, replaces
// the project's checks with those given, in order; ci_local_only=<command>
// does so for its local-only checks, and empty clears them;
// test_command.<runner>=<command> names a one-test command.
func (a App) parseProjectSet(name string, pairs []string) (apiCall, error) {
	pairs, localOnly, setLocal := localOnlyPairs(pairs)
	pairs, testCmds := testCommandPairs(pairs)
	base, changes, checks, err := setPairs(pairs)
	if err != nil {
		fmt.Fprintf(a.Stderr, "afm project set: %v\n", err)
		return nil, errUsage
	}
	by := a.by()
	type step func(ctx context.Context, c *api.Client, w io.Writer) error
	steps := []step{func(ctx context.Context, c *api.Client, w io.Writer) error {
		return setProjectBase(ctx, c, w, name, by, base)
	}}
	if len(checks) > 0 {
		steps = append(steps, func(ctx context.Context, c *api.Client, w io.Writer) error {
			return setProjectChecks(ctx, c, w, name, by, checks)
		})
	}
	if setLocal {
		steps = append(steps, func(ctx context.Context, c *api.Client, w io.Writer) error {
			return setProjectLocalOnly(ctx, c, w, name, by, localOnly)
		})
	}
	if len(testCmds) > 0 {
		steps = append(steps, func(ctx context.Context, c *api.Client, w io.Writer) error {
			return setProjectTestCommands(ctx, c, w, name, by, testCmds)
		})
	}
	steps = append(steps, func(ctx context.Context, c *api.Client, w io.Writer) error {
		return setProjectSettings(ctx, c, w, name, by, changes)
	})
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		for _, s := range steps {
			if err := s(ctx, c, w); err != nil {
				return err
			}
		}
		return nil
	}, nil
}

// setPairs reads afm project set's pairs, less its ci_local_only= ones:
// the base= branch, the settings and the check= commands.
func setPairs(pairs []string) (string, map[string]any, []string, error) {
	pairs, base, err := basePair(pairs)
	if err != nil {
		return "", nil, nil, err
	}
	changes, checks, err := projectChanges(pairs)
	return base, changes, checks, err
}

// basePair takes the base= pair out of pairs: the branch it names, the
// last when repeated, or "" when none is given.
func basePair(pairs []string) ([]string, string, error) {
	var rest []string
	base := ""
	for _, p := range pairs {
		v, ok := strings.CutPrefix(p, "base=")
		if !ok {
			rest = append(rest, p)
			continue
		}
		if base = strings.TrimSpace(v); base == "" {
			return nil, "", errors.New("base= needs a branch")
		}
	}
	return rest, base, nil
}

// setProjectBase changes project name's base branch to base, as by; the
// server refuses a branch its remote does not have. The next run builds
// on it. With no base given it does nothing.
func setProjectBase(ctx context.Context, c *api.Client, w io.Writer, name, by, base string) error {
	if base == "" {
		return nil
	}
	p, err := c.UpdateProject(ctx, name, by, map[string]any{"base": base})
	if err != nil {
		return err //nolint:wrapcheck // the client's errors name the call and the field
	}
	return say(w, "Changed %s's base to %s; its next run builds on it.\n", name, p.Options.Base)
}

// setProjectSettings changes project name's settings, as by, and shows
// them; with no changes it does nothing.
func setProjectSettings(ctx context.Context, c *api.Client, w io.Writer, name, by string, changes map[string]any) error {
	if len(changes) == 0 {
		return nil
	}
	s, err := c.SetProjectSettings(ctx, name, by, changes)
	if err != nil {
		return err //nolint:wrapcheck // the client's errors name the call and the setting
	}
	if err := say(w, "Changed %s's settings; its runs take them from their next scaler tick.\n", name); err != nil {
		return err
	}
	return writeSettings(w, s)
}

// projectChanges reads setting=value pairs as the settings they change,
// each a number when it reads as one, and the check= commands, in order.
func projectChanges(pairs []string) (map[string]any, []string, error) {
	changes := map[string]any{}
	var checks []string
	for _, p := range pairs {
		k, v, ok := strings.Cut(p, "=")
		switch {
		case !ok || k == "":
			return nil, nil, fmt.Errorf("%q is not setting=value", p)
		case k == "check" && strings.TrimSpace(v) == "":
			return nil, nil, errors.New("check= needs a command")
		case k == "check":
			checks = append(checks, strings.TrimSpace(v))
			continue
		}
		changes[k] = v
		if n, err := strconv.Atoi(v); err == nil {
			changes[k] = n
		} else if f, err := strconv.ParseFloat(v, 64); err == nil {
			changes[k] = f
		} else if v == "true" || v == "false" {
			changes[k] = v == "true"
		}
	}
	return changes, checks, nil
}

// setProjectChecks replaces project name's checks with checks, as by. Runs
// already building keep theirs; the next run, or a continue, takes these.
func setProjectChecks(ctx context.Context, c *api.Client, w io.Writer, name, by string, checks []string) error {
	p, err := c.UpdateProject(ctx, name, by, map[string]any{"checks": checks})
	if err != nil {
		return err //nolint:wrapcheck // the client's errors name the call and the field
	}
	return say(w, "Changed %s's checks to %s; its next run takes them.\n", name, quotedList(p.Options.Checks))
}

// localOnlyPairs takes the ci_local_only= pairs out of pairs: the commands
// they name, in order, and whether any was given. An empty value names
// none, so ci_local_only= alone clears the project's.
func localOnlyPairs(pairs []string) ([]string, []string, bool) {
	var rest []string
	cmds := []string{}
	given := false
	for _, p := range pairs {
		v, ok := strings.CutPrefix(p, "ci_local_only=")
		if !ok {
			rest = append(rest, p)
			continue
		}
		given = true
		if v = strings.TrimSpace(v); v != "" {
			cmds = append(cmds, v)
		}
	}
	return rest, cmds, given
}

// setProjectLocalOnly replaces project name's local-only checks with cmds,
// as by: checks no pull request runs, met by the builder's recorded
// run_check on the head. The next run, resume or continue takes them.
func setProjectLocalOnly(ctx context.Context, c *api.Client, w io.Writer, name, by string, cmds []string) error {
	p, err := c.UpdateProject(ctx, name, by, map[string]any{"ci_local_only": cmds})
	if err != nil {
		return err //nolint:wrapcheck // the client's errors name the call and the field
	}
	return say(w, "Changed %s's local-only checks to %s; its next run, resume or continue takes them.\n", name, quotedList(p.Options.CILocalOnly))
}

// testCommandPairs takes the test_command.<name>= pairs out of pairs: each
// named one-test command given, in order, with an empty value dropping that
// name.
func testCommandPairs(pairs []string) ([]string, map[string]string) {
	var rest []string
	cmds := map[string]string{}
	for _, p := range pairs {
		k, v, _ := strings.Cut(p, "=")
		n, ok := strings.CutPrefix(k, "test_command.")
		if !ok || n == "" {
			rest = append(rest, p)
			continue
		}
		cmds[n] = strings.TrimSpace(v)
	}
	return rest, cmds
}

// setProjectTestCommands adds cmds to project name's named one-test
// commands, or drops a name given empty, as by. The next run takes them.
func setProjectTestCommands(ctx context.Context, c *api.Client, w io.Writer, name, by string, cmds map[string]string) error {
	p, err := c.Project(ctx, name)
	if err != nil {
		return err //nolint:wrapcheck // the client's errors name the call
	}
	all := maps.Clone(p.Options.TestCommands)
	if all == nil {
		all = map[string]string{}
	}
	for n, cmd := range cmds {
		if cmd == "" {
			delete(all, n)
		} else {
			all[n] = cmd
		}
	}
	p, err = c.UpdateProject(ctx, name, by, map[string]any{"test_commands": all})
	if err != nil {
		return err //nolint:wrapcheck // the client's errors name the call and the field
	}
	return say(w, "Changed %s's one-test commands to %s; its next run takes them.\n", name, api.NamedList(p.Options.TestCommands))
}

// quotedList writes commands so that one holding a space reads as one.
func quotedList(cmds []string) string {
	return fmt.Sprintf("%q", cmds)
}

func writeSettings(w io.Writer, s api.Settings) error {
	rows := []struct {
		name  string
		value any
	}{
		{"builders", s.Builders}, {"qa", s.QA}, {"reviewers", s.Reviewers}, {"max_agents", s.MaxAgents},
		{"max_sandbox", s.MaxSandbox}, {"turn_timeout", s.TurnTimeout}, {"check_timeout", s.CheckTimeout},
		{"review_rounds", s.ReviewRounds}, {"poll", s.Poll}, {"load_cap", s.LoadCap}, {"memory_floor_mb", s.MemoryFloorMB},
		{"cpu_idle_floor", idleFloorText(s)}, {"check_repeat_max", s.CheckRepeatMax},
	}
	for _, r := range rows {
		if err := say(w, "%-15s %v\n", r.name, r.value); err != nil {
			return err
		}
	}
	return nil
}

// idleFloorText is the CPU idle floor in force, saying when it is the
// default.
func idleFloorText(s api.Settings) string {
	if s.CPUIdleFloorDefault {
		return fmt.Sprintf("%v (default)", s.CPUIdleFloor)
	}
	return fmt.Sprint(s.CPUIdleFloor)
}

// writeHistory prints one line per setting changed: when, who, the setting
// and its values before and after.
func writeHistory(w io.Writer, h []api.ProjectChange) error {
	if len(h) == 0 {
		return say(w, "No changes.\n")
	}
	for _, c := range h {
		for _, ch := range c.Changes {
			if err := say(w, "%s  %s  %s  %s -> %s\n", c.At.Local().Format(time.DateTime), c.By, ch.Field, ch.From, ch.To); err != nil {
				return err
			}
		}
	}
	return nil
}

func writeJSONTo(w io.Writer, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("encode: %w", err)
	}
	return say(w, "%s\n", b)
}
