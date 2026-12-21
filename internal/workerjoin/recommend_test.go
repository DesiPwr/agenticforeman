package workerjoin

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func roomy() Facts {
	return Facts{MemoryMB: 32768, CPUs: 10, DockerUp: true, DockerMemoryMB: 16384, DiskFreeMB: 200000,
		ClaudeLoggedIn: true, PlanUsage: 0.2, GitHubLogin: "ann", PushRepos: []string{"acme/a", "acme/b"}}
}

func TestRecommendSlots(t *testing.T) {
	cases := []struct {
		name    string
		facts   func(f *Facts)
		offered int
		want    int
		why     string // a word the reason must hold
	}{
		{"offer is the limit", func(*Facts) {}, 2, 2, "offered"},
		{"memory limits", func(f *Facts) { f.MemoryMB = 12288 }, 6, 2, "memory"},
		{"CPU limits", func(f *Facts) { f.CPUs = 2 }, 6, 1, "CPU"},
		{"Docker memory limits", func(f *Facts) { f.DockerMemoryMB = 4096 }, 6, 2, "Docker"},
		{"Docker down gives none", func(f *Facts) { f.DockerUp = false }, 6, 0, "Docker"},
		{"plan nearly spent gives one", func(f *Facts) { f.PlanUsage = 0.9 }, 6, 1, "plan"},
		{"too little memory gives none", func(f *Facts) { f.MemoryMB = 4096 }, 6, 0, "memory"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := roomy()
			c.facts(&f)
			r := Recommend(f, Offer{Slots: c.offered, Repos: []string{"acme/a"}, Servers: []string{"main"}},
				Conductor{Servers: []string{"main"}, Repos: []string{"acme/a"}})
			if r.Slots != c.want {
				t.Fatalf("slots %d, want %d (%+v)", r.Slots, c.want, r.Reasons)
			}
			why := reasonFor(r, "slots")
			if !strings.Contains(why, c.why) {
				t.Fatalf("slots reason %q does not mention %q", why, c.why)
			}
		})
	}
}

func TestRecommendRepos(t *testing.T) {
	cases := []struct {
		name     string
		push     []string
		offered  []string
		projects []string
		want     []string
		left     map[string]string // repo -> a word of why it was left out
	}{
		{"push access within the projects", []string{"acme/a", "acme/b"}, []string{"acme/a", "acme/b"}, []string{"acme/a", "acme/b"},
			[]string{"acme/a", "acme/b"}, nil},
		{"no push access is left out", []string{"acme/a"}, []string{"acme/a", "acme/b"}, []string{"acme/a", "acme/b"},
			[]string{"acme/a"}, map[string]string{"acme/b": "push"}},
		{"not a project here is left out", []string{"acme/a", "acme/x"}, []string{"acme/a", "acme/x"}, []string{"acme/a"},
			[]string{"acme/a"}, map[string]string{"acme/x": "project"}},
		{"a project not offered is left out", []string{"acme/a", "acme/b"}, []string{"acme/a"}, []string{"acme/a", "acme/b"},
			[]string{"acme/a"}, map[string]string{"acme/b": "offer"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := roomy()
			f.PushRepos = c.push
			r := Recommend(f, Offer{Slots: 1, Repos: c.offered, Servers: []string{"main"}}, Conductor{Servers: []string{"main"}, Repos: c.projects})
			if !slices.Equal(r.Repos, c.want) {
				t.Fatalf("repos %v, want %v", r.Repos, c.want)
			}
			for repo, word := range c.left {
				why := leftOut(r, "repo", repo)
				if !strings.Contains(why, word) {
					t.Fatalf("repo %s left out with %q, want it to mention %q (%+v)", repo, why, word, r.LeftOut)
				}
			}
			if reasonFor(r, "repos") == "" {
				t.Fatal("no reason given for the repos")
			}
		})
	}
}

func TestRecommendServers(t *testing.T) {
	f := roomy()
	r := Recommend(f, Offer{Slots: 1, Repos: []string{"acme/a"}, Servers: []string{"main", "other", "gone"}},
		Conductor{Servers: []string{"main", "other"}, Repos: []string{"acme/a"}})
	if !slices.Equal(r.Servers, []string{"main", "other"}) {
		t.Fatalf("servers %v", r.Servers)
	}
	if why := leftOut(r, "server", "gone"); !strings.Contains(why, "not a server") {
		t.Fatalf("server gone left out with %q", why)
	}
	// With no repo it can build, every server is left out, saying so.
	f.PushRepos = nil
	r = Recommend(f, Offer{Slots: 1, Repos: []string{"acme/a"}, Servers: []string{"main"}},
		Conductor{Servers: []string{"main"}, Repos: []string{"acme/a"}})
	if len(r.Servers) != 0 {
		t.Fatalf("servers %v with no repos", r.Servers)
	}
	if why := leftOut(r, "server", "main"); !strings.Contains(why, "no repo") {
		t.Fatalf("server main left out with %q", why)
	}
}

func TestNarrowRefusesWidening(t *testing.T) {
	offer := Offer{Slots: 2, Repos: []string{"acme/a", "acme/b"}, Servers: []string{"main"}}
	ok := []Offer{
		{Slots: 2, Repos: []string{"acme/a", "acme/b"}, Servers: []string{"main"}},
		{Slots: 1, Repos: []string{"acme/b"}, Servers: []string{"main"}},
		{Slots: 0, Repos: nil, Servers: nil},
	}
	for _, o := range ok {
		if err := Narrows(offer, o); err != nil {
			t.Fatalf("Narrows(%+v) = %v, want ok", o, err)
		}
	}
	bad := map[string]Offer{
		"more slots":     {Slots: 3, Repos: []string{"acme/a"}, Servers: []string{"main"}},
		"another repo":   {Slots: 1, Repos: []string{"acme/a", "acme/c"}, Servers: []string{"main"}},
		"another server": {Slots: 1, Repos: []string{"acme/a"}, Servers: []string{"main", "x"}},
		"all servers":    {Slots: 1, Repos: []string{"acme/a"}, Servers: []string{AllServers}},
		"negative":       {Slots: -1},
	}
	for name, o := range bad {
		t.Run(name, func(t *testing.T) {
			if err := Narrows(offer, o); !errors.Is(err, ErrWidens) {
				t.Fatalf("Narrows = %v, want ErrWidens", err)
			}
		})
	}
	// An offer of every server allows any server, and every server.
	if err := Narrows(Offer{Servers: []string{AllServers}}, Offer{Servers: []string{"x", AllServers}}); err != nil {
		t.Fatalf("narrowing an offer of all servers: %v", err)
	}
}

func reasonFor(r Recommendation, what string) string {
	for _, x := range r.Reasons {
		if x.What == what {
			return x.Why
		}
	}
	return ""
}

func leftOut(r Recommendation, kind, name string) string {
	for _, l := range r.LeftOut {
		if l.Kind == kind && l.Name == name {
			return l.Why
		}
	}
	return ""
}
