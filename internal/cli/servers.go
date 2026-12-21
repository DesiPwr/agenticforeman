package cli

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"strings"
	"text/tabwriter"
)

// serverFlag is the flag every API command takes to name the server it
// calls, from the operator's ~/.afm/servers.toml.
const serverFlag = "--server"

// takeServer removes --server <name> or --server=<name> from args, before
// any "--", and returns the name and the rest for the command's own flags.
func takeServer(args []string) (name string, rest []string, err error) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return name, append(rest, args[i:]...), nil
		}
		v, ok := strings.CutPrefix(arg, serverFlag+"=")
		if arg == serverFlag {
			if i+1 == len(args) {
				return "", nil, fmt.Errorf("%s wants a server name", serverFlag)
			}
			i++
			v, ok = args[i], true
		}
		if !ok {
			rest = append(rest, arg)
			continue
		}
		if v == "" {
			return "", nil, fmt.Errorf("%s wants a server name", serverFlag)
		}
		name = v
	}
	return name, rest, nil
}

// uiServer reads afm ui's optional server name, which says the same as
// --server.
func uiServer(flagged string, args []string) (string, []string, error) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return flagged, args, nil
	}
	if flagged != "" && flagged != args[0] {
		return "", nil, fmt.Errorf("server named twice: %s and %s=%s", args[0], serverFlag, flagged)
	}
	return args[0], args[1:], nil
}

// ServerState is one named server as afm servers shows it: whether it
// answers, its version (the one it runs when up, else the one its binary
// would run), its release channel, and why it is not up when it is not.
type ServerState struct {
	Name    string
	Addr    string
	Up      bool
	Version string
	Channel string
	Why     string
}

// ServersFunc reads the named servers and asks each how it is.
type ServersFunc func(ctx context.Context) ([]ServerState, error)

// serversCommand does `afm servers`: list the named servers, whether each
// is up, its version and its UI address. It needs no server of its own.
func (a App) serversCommand(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("afm servers", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(a.Stderr, "afm servers: want no arguments")
		return exitUsage
	}
	if a.ServersFn == nil {
		fmt.Fprintln(a.Stderr, "afm servers: no servers to read")
		return exitFailed
	}
	list, err := a.ServersFn(ctx)
	if err == nil {
		err = printServers(a, list)
	}
	if err != nil {
		fmt.Fprintf(a.Stderr, "afm servers: %v\n", err)
		return exitFailed
	}
	return exitOK
}

func printServers(a App, list []ServerState) error {
	if len(list) == 0 {
		return say(a.Stdout, "No servers are named. Name them in ~/.afm/servers.toml, for example:\n\n"+
			"[servers.team]\naddr = \"127.0.0.1:7766\"\ntoken_file = \"~/.afm/team/api.token\"\n")
	}
	tw := tabwriter.NewWriter(a.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tSTATE\tVERSION\tCHANNEL\tUI\t")
	for _, s := range list {
		state := "down"
		if s.Up {
			state = "up"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\thttp://%s/\t%s\n", s.Name, state, cmp.Or(s.Version, "-"), cmp.Or(s.Channel, "-"), s.Addr, s.Why)
	}
	if err := tw.Flush(); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	return nil
}
