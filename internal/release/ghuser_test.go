package release

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

// updaterAs installs without the web UI, with env added to the test's own
// and gh account user (none when "") for reading the afm repo.
func (f fixture) updaterAs(t *testing.T, user string, env ...string) *Updater {
	t.Helper()
	u, err := NewUpdater(UpdaterConfig{
		Repo: f.operator, Remote: "origin", GitHubRepo: "o/r", InstallPath: f.install,
		GHBin: os.Args[0], Env: append(append(os.Environ(), "FAKE_GH_DIR="+f.ghDir), env...),
		NoUI: true, GHUser: user,
	})
	if err != nil {
		t.Fatalf("NewUpdater: %v", err)
	}
	return u
}

// A machine whose own gh login cannot read afm's repo (a worker signed in to
// a company account) cannot read the release's CI: the error says so. With
// a gh account named for afm updates, the update goes through on that
// account's token.
func TestUpdateWhenTheDefaultGitHubLoginIsRefused(t *testing.T) {
	f := newFixture(t)
	f.ci(t, passed)
	write(t, f.ghDir, "refuse", "personal-token")
	write(t, f.ghDir, "token-me", "personal-token")

	_, err := f.updaterAs(t, "", "GH_TOKEN=company-token").Update(t.Context(), "v0.1.0")
	if !errors.Is(err, ErrRepoUnreadable) {
		t.Fatalf("with the machine's own login, err = %v, want ErrRepoUnreadable", err)
	}
	if !strings.Contains(err.Error(), "Could not resolve to a Repository") {
		t.Errorf("err = %v, want gh's own reason", err)
	}
	if _, err := os.Stat(f.install); err == nil {
		t.Fatal("installed without reading CI")
	}

	out, err := f.updaterAs(t, "me", "GH_TOKEN=company-token").Update(t.Context(), "v0.1.0")
	if err != nil || !out.Installed {
		t.Fatalf("with the afm gh account, Update = %+v, %v", out, err)
	}
	if got := installedVersion(t, f.install); !strings.HasPrefix(got, "afm v0.2.0") {
		t.Errorf("installed binary says %q", got)
	}
}

// A gh account with no token on this machine fails the update, naming the
// account.
func TestUpdateWithAnUnknownGitHubUser(t *testing.T) {
	f := newFixture(t)
	f.ci(t, passed)
	_, err := f.updaterAs(t, "nobody").Update(t.Context(), "v0.1.0")
	if err == nil || !strings.Contains(err.Error(), "gh account nobody") {
		t.Fatalf("err = %v, want one naming the gh account", err)
	}
}

// The afm account's token reaches only the calls that read afm's repo: the
// build runs on the machine's own environment.
func TestGitHubUserTokenStaysOutOfTheBuild(t *testing.T) {
	u := &Updater{cfg: UpdaterConfig{Env: []string{"GH_TOKEN=company", "PATH=/bin"}}}
	got := u.readEnv("personal")
	if !slices.Contains(got, "GH_TOKEN=personal") || slices.Contains(got, "GH_TOKEN=company") {
		t.Errorf("readEnv = %v, want the afm account's token only", got)
	}
	if !slices.Contains(u.cfg.Env, "GH_TOKEN=company") {
		t.Errorf("readEnv changed the machine's own environment: %v", u.cfg.Env)
	}
	if got := u.readEnv(""); !slices.Equal(got, u.cfg.Env) {
		t.Errorf("readEnv without an account = %v, want the machine's own", got)
	}
}
