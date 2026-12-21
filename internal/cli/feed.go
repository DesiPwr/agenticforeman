package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// printFeed prints the operator feed: each item on a line, its server
// first when it has a name, then what it waits on and what can be done,
// indented; then what is merging and what afm resolved itself.
func printFeed(w io.Writer, f api.Feed) error {
	var b strings.Builder
	if len(f.Items) == 0 {
		b.WriteString("Nothing needs you.\n")
	}
	for _, it := range f.Items {
		feedLine(&b, it)
	}
	if len(f.Merging) > 0 {
		b.WriteString("\nMerging\n")
		for _, m := range f.Merging {
			fmt.Fprintf(&b, "%s%s  %s  %s: %s\n", serverPrefix(m.Server), m.Ticket, prRef(m.PR), m.Waits, m.Why)
		}
	}
	if len(f.Resolved) > 0 {
		b.WriteString("\nafm resolves itself\n")
		for _, n := range f.Resolved {
			fmt.Fprintf(&b, "%s%s\n", serverPrefix(n.Server), n.Text)
		}
	}
	return say(w, "%s", b.String())
}

func feedLine(b *strings.Builder, it api.FeedItem) {
	fmt.Fprintf(b, "%s%s  %s\n", serverPrefix(it.Server), it.Kind, it.Title)
	fmt.Fprintf(b, "    why: %s", it.Why)
	if it.Unblocks > 0 {
		fmt.Fprintf(b, "; unblocks %d", it.Unblocks)
	}
	if it.Since != nil {
		fmt.Fprintf(b, "; since %s", it.Since.Local().Format("Jan 2 15:04"))
	}
	b.WriteString("\n")
	if it.Details != "" && it.Details != it.Title {
		for line := range strings.SplitSeq(it.Details, "\n") {
			fmt.Fprintf(b, "    %s\n", strings.TrimSpace(line))
		}
	}
	if len(it.Options) > 0 {
		fmt.Fprintf(b, "    options: %s\n", options(it.Options))
	}
	if hint := replyHint(it); hint != "" {
		fmt.Fprintf(b, "    reply: %s\n", hint)
	}
}

// options lists an item's options with what marks each one.
func options(os []api.FeedOption) string {
	var opts []string
	for _, o := range os {
		s := o.ID + " (" + o.Label
		if o.Recommended {
			s += ", recommended"
		}
		if !o.Undo {
			s += ", cannot be undone"
		}
		opts = append(opts, s+")")
	}
	return strings.Join(opts, "; ")
}

// replyHint is how to answer a question or message item from the command
// line, naming its server when the feed joins several.
func replyHint(it api.FeedItem) string {
	kind, id, ok := strings.Cut(it.ID, ":")
	if !ok || (kind != "question" && kind != "message") {
		return ""
	}
	server := ""
	if it.Server != "" {
		server = "--server " + it.Server + " "
	}
	return fmt.Sprintf(`afm reply %s--run %d %s "<text>"`, server, it.Run, id)
}

func serverPrefix(server string) string {
	if server == "" {
		return ""
	}
	return "[" + server + "] "
}
