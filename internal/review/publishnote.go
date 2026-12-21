package review

import (
	"context"
	"fmt"
	"strings"
)

// publishNote tells QA and the reviewer that the gate runs before afm
// publishes, and gives them the text afm will publish. Without it a
// reviewer reading the open pull request on GitHub raised its being behind
// the worktree, and its body lacking a line the pack's rules require, as
// must-fix: neither the builder can fix, as it may not push and afm writes
// the body after the gate.
func publishNote(ctx context.Context, in Input) string {
	var b strings.Builder
	b.WriteString("\nPublishing: afm pushes this branch, and opens or updates its pull request, only after this gate passes.")
	if in.PR > 0 {
		fmt.Fprintf(&b, " Pull request #%d is open from an earlier round: it and the branch on the remote being behind this worktree is expected, and is not a finding."+
			" When it publishes, afm writes the summary below, and the builder's sections (pr_section), into its description.", in.PR)
	} else {
		b.WriteString(" No pull request is open yet, and none needs to be: that is expected, and is not a finding.")
	}
	b.WriteString(" Judge any rule about the pull request's text (its summary, a line it must carry) against the text afm will publish," +
		" below, not against the body on GitHub. A finding the builder cannot act on before afm publishes, such as commits" +
		" not yet pushed or the pull request's body on GitHub, is never must-fix. The builder sets the summary with its" +
		" report, and afm adds its own sections, including any from this gate's result.\n\n")
	if strings.TrimSpace(in.Summary) == "" {
		if in.PR > 0 {
			b.WriteString("This round gives no new summary: afm keeps the pull request's summary, and sets the builder's sections in it.\n")
		} else {
			b.WriteString("The builder has given no summary yet.\n")
		}
		return b.String()
	}
	text := in.Summary
	if in.Published != nil {
		text = in.Published(ctx, in.Summary)
	}
	text = strings.TrimSpace(text)
	fmt.Fprintf(&b, "The pull request text afm will publish:\n\n----- begin -----\n%s\n----- end -----\n", text)
	return b.String()
}
