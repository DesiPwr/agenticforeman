package pack

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadReadsAGitHubTracker(t *testing.T) {
	tests := []struct {
		name, toml string
		want       Tracker
	}{
		{"repo and prefix", "[tracker]\nkind = \"github\"\nrepo = \"acme/web\"\nprefix = \"AFM\"\n",
			Tracker{Kind: KindGitHub, Repo: "acme/web", Prefix: "AFM", Team: "AFM"}},
		{"the prefix from the repo", "[tracker]\nkind = \"github\"\nrepo = \"acme/my-web.app\"\n",
			Tracker{Kind: KindGitHub, Repo: "acme/my-web.app", Prefix: "MYWEBAPP", Team: "MYWEBAPP"}},
		{"a team equal to the prefix", "[tracker]\nkind = \"github\"\nrepo = \"acme/web\"\nprefix = \"W\"\nteam = \"W\"\nproject = \"Q1\"\n",
			Tracker{Kind: KindGitHub, Repo: "acme/web", Prefix: "W", Team: "W", Project: "Q1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, "pack.toml"), tt.toml)
			p, err := Load(dir)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if p.Tracker.Kind != tt.want.Kind || p.Tracker.Repo != tt.want.Repo || p.Tracker.Prefix != tt.want.Prefix ||
				p.Tracker.Team != tt.want.Team || p.Tracker.Project != tt.want.Project {
				t.Errorf("tracker = %+v, want %+v", p.Tracker, tt.want)
			}
		})
	}
}

func TestLoadRefusesABadGitHubTracker(t *testing.T) {
	tests := []struct{ name, toml, want string }{
		{"no repo", "[tracker]\nkind = \"github\"\nprefix = \"A\"\n", "repo"},
		{"a repo not owner/name", "[tracker]\nkind = \"github\"\nrepo = \"web\"\n", `"web"`},
		{"a lower case prefix", "[tracker]\nkind = \"github\"\nrepo = \"a/web\"\nprefix = \"afm\"\n", `"afm"`},
		{"a prefix with a hyphen", "[tracker]\nkind = \"github\"\nrepo = \"a/web\"\nprefix = \"A-B\"\n", `"A-B"`},
		{"a repo name with no letter", "[tracker]\nkind = \"github\"\nrepo = \"a/123\"\n", "prefix"},
		{"a team other than the prefix", "[tracker]\nkind = \"github\"\nrepo = \"a/web\"\nprefix = \"W\"\nteam = \"Eng\"\n", `team "Eng"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, "pack.toml"), tt.toml)
			_, err := Load(dir)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Load = %v, want an error mentioning %s", err, tt.want)
			}
		})
	}
}

func TestGitHubPrefix(t *testing.T) {
	for repo, want := range map[string]string{
		"acme/web": "WEB", "acme/agentic-foreman": "AGENTICFOREMAN", "acme/2fa-app": "FAAPP", "acme/x.y_z": "XYZ",
		"acme/123": "", "web": "", "": "", "acme/Web9": "WEB9",
	} {
		if got := GitHubPrefix(repo); got != want {
			t.Errorf("GitHubPrefix(%q) = %q, want %q", repo, got, want)
		}
	}
}

func TestForRepoFillsOnlyAGitHubTrackerWithNoRepo(t *testing.T) {
	tests := []struct {
		name       string
		p          Pack
		repo, team string
		want       Tracker
	}{
		{"no pack, prefix from the repo", Default(), "acme/web", "", Tracker{Kind: KindGitHub, Repo: "acme/web", Prefix: "WEB", Team: "WEB"}},
		{"no pack, the run's team is the prefix", Default(), "acme/web", "AFM", Tracker{Kind: KindGitHub, Repo: "acme/web", Prefix: "AFM", Team: "AFM"}},
		{"no pack, no repo", Default(), "", "", Tracker{Kind: KindGitHub}},
		{"a pack naming its repo keeps it", Pack{Tracker: Tracker{Kind: KindGitHub, Repo: "o/tickets", Prefix: "T", Team: "T"}}, "acme/web", "X",
			Tracker{Kind: KindGitHub, Repo: "o/tickets", Prefix: "T", Team: "T"}},
		{"a linear pack is left alone", Pack{Tracker: Tracker{Kind: KindLinear, Team: "J"}}, "acme/web", "",
			Tracker{Kind: KindLinear, Team: "J"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.p.ForRepo(tt.repo, tt.team).Tracker
			if got.Kind != tt.want.Kind || got.Repo != tt.want.Repo || got.Prefix != tt.want.Prefix || got.Team != tt.want.Team {
				t.Errorf("ForRepo = %+v, want %+v", got, tt.want)
			}
		})
	}
}
