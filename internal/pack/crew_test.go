package pack

import (
	"maps"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadReadsTheCrew(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "pack.toml"), `[tracker]
kind = "linear"
team = "J"

[crew]
builder_min = 1
builder_max = 3   # one machine
qa_max = 1
reviewer_min = 1
max_agents = 8
`)
	p, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := map[string]int{"builder_min": 1, "builder_max": 3, "qa_max": 1, "reviewer_min": 1, "max_agents": 8}
	if !maps.Equal(p.Crew, want) {
		t.Errorf("crew = %v, want %v", p.Crew, want)
	}
}

func TestLoadWithoutACrewKeepsNone(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "pack.toml"), "[tracker]\nkind = \"linear\"\nteam = \"J\"\n")
	p, err := Load(dir)
	if err != nil || p.Crew != nil {
		t.Errorf("Load = %+v, %v; want no crew", p.Crew, err)
	}
}

func TestLoadRefusesABadCrew(t *testing.T) {
	const tr = "[tracker]\nkind = \"linear\"\nteam = \"J\"\n"
	for name, tc := range map[string]struct{ toml, want string }{
		"unknown key":             {tr + "[crew]\nbuilders = 3\n", `"builders"`},
		"a string":                {tr + "[crew]\nqa_max = \"2\"\n", "qa_max"},
		"negative":                {tr + "[crew]\nqa_max = -1\n", "qa_max"},
		"a number for a string":   {"[tracker]\nkind = \"linear\"\nteam = 5\n", "team"},
		"a number in no section":  {"max_agents = 6\n", "outside"},
		"a number that overflows": {tr + "[crew]\nmax_agents = 99999999999999999999\n", "max_agents"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, "pack.toml"), tc.toml)
			_, err := Load(dir)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Load = %v, want an error naming %s", err, tc.want)
			}
		})
	}
}
