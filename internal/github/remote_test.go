package github

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestRepoOfURL(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		url, want string
	}{
		{"git@github.com:Owner/name.git", "Owner/name"},
		{"git@github-personal:DesiPwr/agenticforeman.git", "DesiPwr/agenticforeman"},
		{"https://github.com/owner/name", "owner/name"},
		{"https://github.com/owner/name.git/", "owner/name"},
		{"https://user@github.com/owner/name.git", "owner/name"},
		{"ssh://git@github.com/owner/name.git", "owner/name"},
		{"ssh://git@github.com:22/owner/name.git", "owner/name"},
		{"file:///tmp/x/owner/name.git", "owner/name"},
		{"/tmp/x/owner/name.git", "owner/name"},
		{"name.git", ""},
		{"", ""},
	} {
		if got := RepoOfURL(tc.url); got != tc.want {
			t.Errorf("RepoOfURL(%q) = %q, want %q", tc.url, got, tc.want)
		}
	}
}

// cloneWithRemotes is a git repo whose remotes are as given, by name.
func cloneWithRemotes(t *testing.T, remotes map[string]string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "clone")
	gitT(t, filepath.Dir(dir), "init", "-q", dir)
	for name, url := range remotes {
		gitT(t, dir, "remote", "add", name, url)
	}
	return dir
}

func TestCheckRemote(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	afm := "git@github-personal:DesiPwr/agenticforeman.git"
	for _, tc := range []struct {
		name    string
		remotes map[string]string
		remote  string
		wantErr []string // empty: no error
	}{
		{name: "matches in another form and case", remotes: map[string]string{"origin": "https://github.com/acme/Core-Services.git"}, remote: "origin"},
		{name: "names another repo", remotes: map[string]string{"origin": afm}, remote: "origin",
			wantErr: []string{"DesiPwr/agenticforeman", "acme/core-services", "origin"}},
		{name: "has no such remote", remotes: map[string]string{"upstream": afm}, remote: "origin",
			wantErr: []string{"no remote origin", "acme/core-services"}},
		{name: "another remote matches", remotes: map[string]string{"origin": afm, "ss": "git@github.com:acme/core-services.git"}, remote: "origin",
			wantErr: []string{"DesiPwr/agenticforeman", "--remote ss"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := cloneWithRemotes(t, tc.remotes)
			checkRefusal(t, CheckRemote(ctx, dir, tc.remote, "acme/core-services"), dir, tc.wantErr)
		})
	}
}

// checkRefusal fails t unless err refuses the clone at dir naming each of
// want, or is nil when want is empty.
func checkRefusal(t *testing.T, err error, dir string, want []string) {
	t.Helper()
	if len(want) == 0 {
		if err != nil {
			t.Fatalf("CheckRemote: %v", err)
		}
		return
	}
	if !errors.Is(err, ErrWrongRemote) {
		t.Fatalf("CheckRemote = %v, want ErrWrongRemote", err)
	}
	for _, w := range append(want, dir) {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("error %q does not name %q", err, w)
		}
	}
}
