package github

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/cmdout"
)

// ErrNotMergeable means a repo's own pre-push hook refused a push because
// the branch does not merge cleanly into its base, as a repo's sonar
// hook can. Nothing was pushed; the caller merges the base in.
var ErrNotMergeable = errors.New("push refused: the branch does not merge cleanly into its base")

// notMergeable matches a refusal that says the branch does not merge
// cleanly into its base.
var notMergeable = regexp.MustCompile(`(?i)(does not|doesn't|did not|cannot|can't|not) merge cleanly|merge conflict`)

// HookRefused is a push the repo's own pre-push hook refused for something
// in the change, such as a lint or static-analysis finding.
// Nothing was pushed; the builder can fix the findings and afm push again.
type HookRefused struct {
	Branch string
	// Findings is what the hook said, colour codes and noise gone
	// (cmdout.Findings), for the builder to fix.
	Findings string
}

func (e *HookRefused) Error() string {
	return fmt.Sprintf("push %s: the repo's pre-push hook refused it: %s", e.Branch, cmdout.Why(e.Findings))
}

// notTheChange matches a failed push's output that says the hook could not
// judge the change (it could not run, reach a service or sign in), or that
// the push never reached it: no fix round mends any of these.
var notTheChange = regexp.MustCompile(`(?i)command not found|not found: |cannot run|cannot exec|permission denied|` +
	`no such file or directory|could not resolve|unable to access|could not read (username|password|from remote)|` +
	`does not appear to be a git repository|repository not found|authenticat|unauthori[sz]ed|forbidden|\b40[13]\b|` +
	`timed? ?out|connection (refused|reset|closed)|network|socket|ENOTFOUND|ECONNREFUSED|ECONNRESET|ETIMEDOUT|EAI_AGAIN`)

// hookRefusal is the push's failure as the repo's pre-push hook's refusal
// of the change, when it reads as one: the repo has a pre-push hook and
// nothing in out says the hook could not do its job. why is the lines that
// say it could not, when they do.
func hookRefusal(ctx context.Context, dir, branch, out string) (refused *HookRefused, why string) {
	clean := cmdout.Strip(out)
	var lines []string
	for _, l := range strings.Split(clean, "\n") {
		if notTheChange.MatchString(l) {
			lines = append(lines, strings.TrimSpace(l))
		}
	}
	if len(lines) > 0 {
		return nil, strings.Join(lines, "; ")
	}
	if !hasPrePush(ctx, dir) {
		return nil, ""
	}
	return &HookRefused{Branch: branch, Findings: cmdout.Findings(out)}, ""
}

// hasPrePush says whether the repo in dir has an executable pre-push hook,
// wherever core.hooksPath puts it.
func hasPrePush(ctx context.Context, dir string) bool {
	path, err := gitSafe(ctx, dir, "rev-parse", "--git-path", "hooks/pre-push")
	if err != nil || path == "" {
		return false
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}
