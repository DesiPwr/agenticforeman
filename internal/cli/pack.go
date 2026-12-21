package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
)

// PackCheckFunc prints a pack's setup steps to w, then checks the pack,
// returning every failure.
type PackCheckFunc func(ctx context.Context, dir string, w io.Writer) error

const packUsage = "Usage: afm pack check --pack <dir>\n"

func (a App) packCommand(ctx context.Context, args []string) int {
	if len(args) == 0 {
		fmt.Fprint(a.Stderr, packUsage)
		return exitUsage
	}
	if args[0] != "check" {
		fmt.Fprintf(a.Stderr, "afm pack: unknown command %q\n%s", args[0], packUsage)
		return exitUsage
	}
	var dir string
	fs := flag.NewFlagSet("afm pack check", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	fs.StringVar(&dir, "pack", "", "the pack directory, holding pack.toml (required)")
	if err := fs.Parse(args[1:]); err != nil {
		return exitUsage
	}
	switch {
	case fs.NArg() > 0:
		fmt.Fprintf(a.Stderr, "afm pack check: unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	case dir == "":
		fmt.Fprintln(a.Stderr, "afm pack check: --pack is required")
		return exitUsage
	}
	if err := a.PackCheckFn(ctx, dir, a.Stdout); err != nil {
		fmt.Fprintf(a.Stderr, "afm pack check: %v\n", err)
		return exitFailed
	}
	return exitOK
}
