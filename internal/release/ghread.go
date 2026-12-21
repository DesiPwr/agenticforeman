package release

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// refusals are what gh prints when GitHub refuses a login the repository:
// GitHub answers a private repository a login may not read as if it did not
// exist.
var refusals = []string{"Could not resolve to a Repository", "HTTP 404", "HTTP 403", "HTTP 401"}

// gh runs the configured gh with env and returns what it prints. A refusal
// of the login wraps ErrRepoUnreadable; every failure carries gh's own
// reason.
func (u *Updater) gh(ctx context.Context, env []string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, u.cfg.GHTimeout)
	defer cancel()
	//nolint:gosec // G204: the configured gh with afm's own arguments.
	cmd := exec.CommandContext(ctx, u.cfg.GHBin, args...)
	cmd.Env = append(append([]string(nil), env...), "GH_PROMPT_DISABLED=1")
	cmd.WaitDelay = 5 * time.Second
	raw, err := cmd.Output()
	if err == nil {
		return raw, nil
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, fmt.Errorf("timed out after %s: %w", u.cfg.GHTimeout, err)
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return nil, fmt.Errorf("run gh: %w", err)
	}
	why := strings.TrimSpace(string(exit.Stderr))
	for _, r := range refusals {
		if strings.Contains(why, r) {
			return nil, fmt.Errorf("%s: %w: %s", u.cfg.GitHubRepo, ErrRepoUnreadable, why)
		}
	}
	return nil, fmt.Errorf("%w: %s", err, why)
}

// ghToken is the token of the gh account named for afm updates, "" when
// none is named. gh is asked without the machine's GH_TOKEN, which would
// otherwise stand in for the account's own.
func (u *Updater) ghToken(ctx context.Context) (string, error) {
	if u.cfg.GHUser == "" {
		return "", nil
	}
	raw, err := u.gh(ctx, withoutTokens(u.cfg.Env), "auth", "token", "-u", u.cfg.GHUser)
	token := strings.TrimSpace(string(raw))
	if err == nil && token == "" {
		err = errors.New("gh printed no token")
	}
	if err != nil {
		return "", fmt.Errorf("read the token of gh account %s, which reads afm's repo for updates: %w; sign it in on this machine with gh auth login",
			u.cfg.GHUser, err)
	}
	return token, nil
}

// readEnv is the environment that reads afm's repo: the machine's own, with
// token in place of any GitHub token it has. Only the calls that read the
// repo get it; the build runs on the machine's own.
func (u *Updater) readEnv(token string) []string {
	if token == "" {
		return u.cfg.Env
	}
	return append(withoutTokens(u.cfg.Env), "GH_TOKEN="+token)
}

// withoutTokens is env without the GitHub tokens gh reads ahead of its own
// login.
func withoutTokens(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return name == "GH_TOKEN" || name == "GITHUB_TOKEN" || name == "GH_ENTERPRISE_TOKEN" || name == "GITHUB_ENTERPRISE_TOKEN"
	})
}
