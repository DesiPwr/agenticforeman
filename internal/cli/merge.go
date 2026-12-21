package cli

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// mergeFlags are the flags afm merge reads with no value; interspersed
// takes every flag to have one, so these go first.
var mergeFlags = []string{"yes", "ready", "stop-running"}

// parseMerge reads `afm merge [--yes] <ticket>` and `afm merge --epic <key>
// --ready [--yes]`. With no --run, a ticket's run is the newest one with a
// pull request for it, in --github-repo when given. Either asks the person
// to confirm before anything merges; --yes is that confirm.
func (a App) parseMerge(args []string) (apiCall, error) {
	fs, run := a.flags("merge")
	// Who merges is $USER, or operator, as for afm resume.
	o := api.MergeOptions{By: cmp.Or(a.getenv("USER"), "operator")}
	fs.StringVar(&o.GitHubRepo, "github-repo", "", "GitHub repository as owner/name, when tickets of more than one share a key")
	fs.StringVar(&o.Method, "method", "", "merge method: squash or merge (default the repo's own: squash where it allows one)")
	epic := fs.String("epic", "", "merge an epic's pull requests; with --ready, every one ready to merge")
	ready := fs.Bool("ready", false, "with --epic, merge every ready pull request, one at a time in build order")
	fs.StringVar(&o.AheadOfOrder, "ahead-of-order", "",
		"merge it ahead of its merge order, though a ticket it merges after has not merged; give why, which afm records with who")
	fs.BoolVar(&o.StopRunning, "stop-running", false,
		"merge it though afm runs a CI fix round, a builder turn or the review gate on it: afm stops that first and records it")
	yes := fs.Bool("yes", false, "confirm without being asked")
	var first, rest []string
	for _, arg := range args {
		if slices.Contains(mergeFlags, strings.TrimLeft(arg, "-")) {
			first = append(first, arg)
			continue
		}
		rest = append(rest, arg)
	}
	want, what := 1, "one ticket, or --epic <key> --ready"
	if slices.ContainsFunc(rest, func(s string) bool { return strings.TrimLeft(strings.SplitN(s, "=", 2)[0], "-") == "epic" }) {
		want, what = 0, "--epic <key> --ready and no ticket"
	}
	ref, keys, err := a.parse(fs, run, append(first, interspersed(rest)...), want, what)
	if err != nil {
		return nil, err
	}
	if (*epic != "") != *ready {
		fmt.Fprintln(a.Stderr, "afm merge: --epic and --ready go together: afm merge --epic <key> --ready")
		return nil, errUsage
	}
	if o.Method != "" && o.Method != "squash" && o.Method != "merge" {
		// Rebasing rewrites the branch's commits, so afm never offers it.
		fmt.Fprintf(a.Stderr, "afm merge: --method %q is not squash or merge\n", o.Method)
		return nil, errUsage
	}
	confirm := a.confirmer(*yes)
	if *epic != "" {
		return func(ctx context.Context, c *api.Client, w io.Writer) error {
			return mergeEpicReady(ctx, c, w, *epic, o.By, confirm)
		}, nil
	}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		return mergeOne(ctx, c, w, ref, keys[0], o, confirm)
	}, nil
}

// confirmer asks a yes or no question on stdin and says whether the answer
// is yes. yes answers it without asking; no answer is no.
func (a App) confirmer(yes bool) func(w io.Writer, question string) (bool, error) {
	var in *bufio.Reader
	if a.Stdin != nil {
		in = bufio.NewReader(a.Stdin)
	}
	return func(w io.Writer, question string) (bool, error) {
		if err := say(w, "%s [y/N] ", question); err != nil {
			return false, err
		}
		if yes {
			return true, say(w, "yes (--yes)\n")
		}
		if in == nil {
			return false, say(w, "\n")
		}
		line, err := in.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return false, fmt.Errorf("read the answer: %w", err)
		}
		answer := strings.ToLower(strings.TrimSpace(line))
		return answer == "y" || answer == "yes", nil
	}
}

// mergeOne checks a ticket's pull request is ready, asks the person to
// confirm it by repo, number and title, and merges it.
func mergeOne(ctx context.Context, c *api.Client, w io.Writer, ref api.RunRef, key string, o api.MergeOptions,
	confirm func(io.Writer, string) (bool, error),
) error {
	pr, err := c.MergeCheck(ctx, ref, key, o.GitHubRepo)
	if err != nil {
		return err //nolint:wrapcheck // the server's error says what failed
	}
	if err := say(w, "%s\n", prLine(pr)); err != nil {
		return err
	}
	// A draft whose only wait is being a draft is marked ready by the
	// merge, which then re-checks it; one whose only wait is its merge
	// order merges with --ahead-of-order.
	ahead := pr.AheadOfOrder && o.AheadOfOrder != ""
	// One afm runs a round on merges only with --stop-running: the server
	// stops the round, then re-checks it as for any merge.
	if pr.Running != "" && o.StopRunning {
		return confirmedMerge(ctx, c, w, ref, key, o, confirm, fmt.Sprintf("Merge %s, stopping its %s first?", prLine(pr), pr.Running))
	}
	if !pr.Ready && !pr.MarksReady && !ahead {
		msg := notReady(pr)
		if pr.AheadOfOrder {
			msg += fmt.Sprintf("; to merge it ahead of its merge order: afm merge %s --ahead-of-order \"<why>\"", key)
		}
		return notReadyMerge(ctx, c, w, ref, key, o, msg)
	}
	question := fmt.Sprintf("Merge %s?", prLine(pr))
	if ahead {
		question = fmt.Sprintf("Merge %s ahead of its merge order (%s)?", prLine(pr), strings.Join(pr.Waits, "; "))
	}
	return confirmedMerge(ctx, c, w, ref, key, o, confirm, question)
}

// confirmedMerge asks the person question and merges once they confirm.
func confirmedMerge(ctx context.Context, c *api.Client, w io.Writer, ref api.RunRef, key string, o api.MergeOptions,
	confirm func(io.Writer, string) (bool, error), question string,
) error {
	if ok, err := confirm(w, question); err != nil || !ok {
		return notConfirmed(w, err)
	}
	res, err := c.Merge(ctx, ref, key, o)
	if err != nil {
		return err //nolint:wrapcheck // the server's error says what failed
	}
	return merged(w, res)
}

// notReadyMerge is afm merge of a pull request that was not ready: it is
// still asked for, unconfirmed, so afm records the request and its refusal,
// and a pull request an earlier afm merge merged reads as Merged, not as a
// refusal. why is what the check said it waits on, said when the
// server refuses too.
func notReadyMerge(ctx context.Context, c *api.Client, w io.Writer, ref api.RunRef, key string, o api.MergeOptions, why string) error {
	o.Unconfirmed = true
	res, err := c.Merge(ctx, ref, key, o)
	if errors.Is(err, api.ErrConflict) {
		return errors.New(why)
	}
	if err != nil {
		return err //nolint:wrapcheck // the server's error says what failed
	}
	return merged(w, res)
}

// merged says a merge afm made. The run moves the ticket on once its event
// source sees the merge. Each producer its merge order skipped follows on
// its own line, with why.
func merged(w io.Writer, res api.MergeResult) error {
	if err := say(w, "Merged %s: %s as %s. The run moves the ticket when it next polls.\n", res.Ticket, res.URL, res.Commit); err != nil {
		return err
	}
	for _, s := range res.Skipped {
		if err := say(w, "  %s\n", s); err != nil {
			return err
		}
	}
	return nil
}

// mergeEpicReady lists an epic's ready pull requests in build order, asks
// the person to confirm them once, and merges them, stopping at the first
// that fails.
func mergeEpicReady(ctx context.Context, c *api.Client, w io.Writer, epic, by string, confirm func(io.Writer, string) (bool, error)) error {
	list, err := c.EpicMerges(ctx, epic)
	if err != nil {
		return err //nolint:wrapcheck // the server's error says what failed
	}
	if err := mergeLines(w, list); err != nil {
		return err
	}
	keys, lines := readyOf(list)
	if len(keys) == 0 {
		return nothingReady(w, list)
	}
	if err := say(w, "Ready to merge in %s:\n%s", epic, lines); err != nil {
		return err
	}
	if ok, err := confirm(w, fmt.Sprintf("Merge these %d pull requests in this order?", len(keys))); err != nil || !ok {
		return notConfirmed(w, err)
	}
	res, err := c.MergeEpicReady(ctx, epic, api.EpicMergeAllRequest{Confirm: true, Tickets: keys, By: by})
	if err != nil {
		return err //nolint:wrapcheck // as above
	}
	for _, m := range res.Merged {
		if err := say(w, "Merged %s: %s as %s.\n", m.Ticket, m.URL, m.Commit); err != nil {
			return err
		}
	}
	if res.Failed == "" {
		return nil
	}
	msg := fmt.Sprintf("stopped at %s: %s", res.Failed, res.Reason)
	if len(res.Left) > 0 {
		msg += "; not tried: " + strings.Join(res.Left, ", ")
	}
	return errors.New(msg)
}

// readyOf are the tickets of list's pull requests ready to merge, in build
// order, and their numbered lines as the confirm lists them.
func readyOf(list api.EpicMerges) ([]string, string) {
	var keys []string
	var lines strings.Builder
	for _, pr := range list.PRs {
		if !pr.Ready && !pr.MarksReady {
			continue
		}
		keys = append(keys, pr.Ticket)
		fmt.Fprintf(&lines, "  %d. %s\n", len(keys), prLine(pr))
	}
	return keys, lines.String()
}

// mergeLines says, per repo that merges in order, who is in its merge line
// with each one's turn, then who stepped out of it and why.
func mergeLines(w io.Writer, list api.EpicMerges) error {
	var b strings.Builder
	repo := ""
	for _, pr := range list.PRs {
		if pr.Line == "" {
			continue
		}
		if pr.Repo != repo {
			repo = pr.Repo
			fmt.Fprintf(&b, "Merge line in %s:\n", repo)
		}
		fmt.Fprintf(&b, "  %s #%d: %s\n", pr.Ticket, pr.PR, pr.Line)
	}
	repo = ""
	for _, s := range list.SteppedOut {
		if s.Repo != repo {
			repo = s.Repo
			fmt.Fprintf(&b, "Stepped out of the merge line in %s:\n", repo)
		}
		name := s.Ticket
		if s.PR != 0 {
			name = fmt.Sprintf("%s #%d", s.Ticket, s.PR)
		}
		fmt.Fprintf(&b, "  %s: %s\n", name, s.Why)
	}
	if b.Len() == 0 {
		return nil
	}
	return say(w, "%s", b.String())
}

// notConfirmed is the end of a merge the person did not confirm: the
// error reading their answer, or else nothing merged.
func notConfirmed(w io.Writer, err error) error {
	if err != nil {
		return err
	}
	return say(w, "Not merged.\n")
}

// nothingReady says an epic has nothing ready to merge, and what each open
// pull request waits on.
func nothingReady(w io.Writer, list api.EpicMerges) error {
	if err := say(w, "Nothing in %s is ready to merge.\n", list.Epic); err != nil {
		return err
	}
	for _, pr := range list.PRs {
		if err := say(w, "  %s: %s\n", pr.Ticket, strings.Join(pr.Waits, "; ")); err != nil {
			return err
		}
	}
	return nil
}

// prLine names a pull request as the confirm asks about it: repo, number,
// title and ticket, and whether it fixes red main.
func prLine(pr api.MergePR) string {
	s := fmt.Sprintf("%s #%d %q (%s)", pr.Repo, pr.PR, pr.Title, pr.Ticket)
	if pr.FixesRed {
		s += ", " + fixesRedMain
	}
	if pr.MarksReady {
		s += ", a draft afm marks ready first"
	}
	return s
}

// fixesRedMain marks a pull request that may merge while main is red.
const fixesRedMain = "fixes red main: its CI passed where main fails"

// notReady says why a pull request cannot merge and what afm is doing
// about it.
func notReady(pr api.MergePR) string {
	msg := fmt.Sprintf("%s's pull request #%d cannot merge: %s", pr.Ticket, pr.PR, strings.Join(pr.Waits, "; "))
	if pr.Doing != "" {
		msg += "; afm is doing: " + pr.Doing
	}
	return msg
}
