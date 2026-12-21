package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"hash/fnv"
	"io"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// defaultWaitEvery is how often afm inbox --wait reads the feed. The feed
// joins every server's, each read bounded by the API's peer timeout, so a
// read every half minute is cheap and a change is seen within one.
const defaultWaitEvery = 30 * time.Second

// parseInbox reads afm inbox: with --wait it reads every server's feed
// until it differs from --since's mark, so a session on the operator's
// machine can leave it running in the background and be woken by the
// change, rather than poll in its conversation.
func (a App) parseInbox(args []string) (apiCall, error) {
	fs, run := a.flags("inbox")
	wait := fs.Bool("wait", false, "wait until every server's feed differs from --since's mark, then print it and its new mark; "+
		"with no --since, print it at once")
	since := fs.String("since", "", "with --wait, the mark an earlier afm inbox --wait printed")
	every := fs.Duration("every", defaultWaitEvery, "with --wait, how often to read the feed")
	ref, _, err := a.parse(fs, run, args, 0, "no arguments")
	if err != nil {
		return nil, err
	}
	var named, timed bool
	fs.Visit(func(f *flag.Flag) {
		named = named || f.Name == "run"
		timed = timed || f.Name == "every"
	})
	switch {
	case !*wait && (*since != "" || timed):
		fmt.Fprintln(a.Stderr, "afm inbox: --since and --every go with --wait")
		return nil, errUsage
	case *wait && named:
		fmt.Fprintln(a.Stderr, "afm inbox: --wait reads every server's feed; leave out --run")
		return nil, errUsage
	case *every <= 0:
		fmt.Fprintln(a.Stderr, "afm inbox: --every must be more than zero")
		return nil, errUsage
	}
	if !*wait {
		return func(ctx context.Context, c *api.Client, w io.Writer) error { return inbox(ctx, c, ref, w) }, nil
	}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		return waitFeed(ctx, c, w, *since, *every)
	}, nil
}

// waitFeed reads the feed until its mark is not since, then prints it and
// its mark. A read that fails ends the wait with the error: a server that
// stopped answering is news too.
func waitFeed(ctx context.Context, c *api.Client, w io.Writer, since string, every time.Duration) error {
	for {
		f, err := c.Feed(ctx, false)
		if err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		ss, err := readSwitches(ctx, c)
		if err != nil {
			return err
		}
		if mark := inboxMark(f, ss); mark != since {
			if err := printFeed(w, f); err != nil {
				return err
			}
			if err := printSwitches(w, ss); err != nil {
				return err
			}
			return say(w, "\nMark: %s (afm inbox --wait --since %s wakes on the next change)\n", mark, mark)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for the feed: %w", ctx.Err())
		case <-time.After(every):
		}
	}
}

// inboxMark is the feed's mark, changed too by a flip of a switch the
// session acts on, so a session waiting in the background hears of it as
// of a new item. With no switches it is the feed's mark alone.
func inboxMark(f api.Feed, ss []api.ServerSwitches) string {
	mark := feedMark(f)
	var said []string
	for _, s := range ss {
		for _, sw := range sessionSwitches {
			said = append(said, fmt.Sprintf("%s/%s=%v", s.Server, sw.name, switchOn(s.Switches, sw.name)))
		}
	}
	if len(said) == 0 {
		return mark
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(mark + "\n" + strings.Join(said, "\n")))
	return fmt.Sprintf("%016x", h.Sum64())
}

// feedMark names what the feed holds: its items, what is merging and what
// afm resolved, as the server orders them. The undo window is a setting,
// not news, so it is left out.
func feedMark(f api.Feed) string {
	f.UndoSeconds = 0
	b, err := json.Marshal(f)
	if err != nil {
		// A Feed is plain data and always marshals; an empty mark would
		// only make the next wait return at once.
		return ""
	}
	h := fnv.New64a()
	_, _ = h.Write(b)
	return fmt.Sprintf("%016x", h.Sum64())
}
