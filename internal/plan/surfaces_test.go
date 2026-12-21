package plan

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

var sampleSurfaces = []Surface{
	{Name: "billing.invoice-api", Paths: []string{"services/billing/api/**", "shared/types/invoice.go"}, Contract: "docs/contracts/invoice-api.md"},
	{Name: "db.migrations", Paths: []string{"**/migrations/**"}, Owner: "db", Additive: true},
}

func TestSurfaceMapRoundTrip(t *testing.T) {
	t.Parallel()
	text := FormatSurfaces(sampleSurfaces)
	got, err := ParseSurfaces([]byte(text))
	if err != nil {
		t.Fatalf("ParseSurfaces(FormatSurfaces): %v\n%s", err, text)
	}
	if !reflect.DeepEqual(got, sampleSurfaces) {
		t.Errorf("round trip =\n%+v\nwant\n%+v\ntext:\n%s", got, sampleSurfaces, text)
	}
}

func TestParseSurfacesAsTheDesignWritesThem(t *testing.T) {
	t.Parallel()
	text := `# .afm/surfaces.toml
[surface."billing.invoice-api"]
paths = ["services/billing/api/**", "shared/types/invoice.go"]
contract = "docs/contracts/invoice-api.md"

[surface."db.migrations"]
paths = [
  "**/migrations/**",
]
owner = "db"          # leases granted by the DB agent, not the architect
additive = true
`
	got, err := ParseSurfaces([]byte(text))
	if err != nil {
		t.Fatalf("ParseSurfaces: %v", err)
	}
	if !reflect.DeepEqual(got, sampleSurfaces) {
		t.Errorf("parsed =\n%+v\nwant\n%+v", got, sampleSurfaces)
	}
}

func TestParseSurfacesRefuses(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{
		"key outside a surface": `paths = ["a"]`,
		"unknown key":           "[surface.\"a\"]\npaths = [\"a\"]\ncolour = \"red\"",
		"other table":           "[other]\n",
		"no paths":              "[surface.\"a\"]\ncontract = \"c.md\"",
		"duplicate surface":     "[surface.\"a\"]\npaths = [\"a\"]\n[surface.\"a\"]\npaths = [\"b\"]",
		"bad bool":              "[surface.\"a\"]\npaths = [\"a\"]\nadditive = yes",
		"bad string":            "[surface.\"a\"]\npaths = [\"a\"]\ncontract = c.md",
		"unclosed list":         "[surface.\"a\"]\npaths = [\"a\"",
		"unquoted name":         "[surface.a]\npaths = [\"a\"]",
		"no equals":             "[surface.\"a\"]\npaths",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseSurfaces([]byte(text)); err == nil {
				t.Errorf("ParseSurfaces(%q) = nil error", text)
			}
		})
	}
}

func TestFormatSurfacesQuotesSafely(t *testing.T) {
	t.Parallel()
	s := []Surface{{Name: `odd "name"`, Paths: []string{`a\b`, `c"d`}}}
	got, err := ParseSurfaces([]byte(FormatSurfaces(s)))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, s) {
		t.Errorf("got %+v, want %+v", got, s)
	}
}

func TestReadAndWriteSurfaceMaps(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	if maps, err := ReadSurfaceMaps(repo); err != nil || len(maps) != 0 {
		t.Fatalf("no maps: %+v, %v", maps, err)
	}
	orbit := SurfaceMap{Epic: "ORBIT: Gen A", Tickets: []string{"ORBIT-1", "ORBIT-2"}, Surfaces: sampleSurfaces}
	path, err := WriteSurfaceMap(repo, orbit)
	if err != nil || path != ".afm/surfaces/orbit-gen-a.toml" {
		t.Fatalf("WriteSurfaceMap = %q, %v", path, err)
	}
	picked := SurfaceMap{Tickets: []string{"B-2", "A-1"}, Surfaces: []Surface{}}
	other, err := WriteSurfaceMap(repo, picked)
	if err != nil || !strings.HasPrefix(other, ".afm/surfaces/tickets-") {
		t.Fatalf("WriteSurfaceMap with no epic = %q, %v", other, err)
	}
	if again, _ := WriteSurfaceMap(repo, SurfaceMap{Tickets: []string{"A-1", "B-2"}}); again != other {
		t.Errorf("the same ticket set is kept as %q and %q", other, again)
	}
	data, err := os.ReadFile(filepath.Join(repo, path))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "epic = \"ORBIT: Gen A\"\ntickets = [\"ORBIT-1\", \"ORBIT-2\"]\n") {
		t.Errorf("file does not name its epic and tickets:\n%s", data)
	}
	maps, err := ReadSurfaceMaps(repo)
	if err != nil || len(maps) != 2 {
		t.Fatalf("ReadSurfaceMaps = %+v, %v", maps, err)
	}
	orbit.Path = path
	if !reflect.DeepEqual(maps[0], orbit) {
		t.Errorf("read %+v\nwant %+v", maps[0], orbit)
	}
}

func TestSurfaceMapCovers(t *testing.T) {
	t.Parallel()
	m := SurfaceMap{Epic: "ORBIT", Tickets: []string{"ORBIT-1", "ORBIT-2"}}
	for _, c := range []struct {
		epic string
		keys []string
		want bool
	}{
		{"ORBIT", []string{"ORBIT-1", "ORBIT-2"}, true},
		{"ORBIT", []string{"ORBIT-2"}, true},
		{"", []string{"ORBIT-1"}, true},
		{"ORBIT", []string{"ORBIT-1", "ORBIT-3"}, false},
		{"XY-3305", []string{"ORBIT-1"}, false},
	} {
		if got := m.Covers(c.epic, c.keys); got != c.want {
			t.Errorf("Covers(%q, %v) = %v, want %v", c.epic, c.keys, got, c.want)
		}
	}
	// A map from before maps named their tickets covers none.
	if (SurfaceMap{}).Covers("", []string{"A-1"}) {
		t.Error("a map with no tickets covers A-1")
	}
}

func TestFindSurfaceMapPrefersTheSameEpic(t *testing.T) {
	t.Parallel()
	maps := []SurfaceMap{
		{Tickets: []string{"A-1"}, Path: "picked"},
		{Epic: "A", Tickets: []string{"A-1"}, Path: "epic"},
	}
	if m, ok := FindSurfaceMap(maps, "A", []string{"A-1"}); !ok || m.Path != "epic" {
		t.Errorf("found %+v, %v; want the epic's map", m, ok)
	}
	if m, ok := FindSurfaceMap(maps, "", []string{"A-1"}); !ok || m.Path != "picked" {
		t.Errorf("found %+v, %v; want the picked map", m, ok)
	}
	if _, ok := FindSurfaceMap(maps, "A", []string{"A-2"}); ok {
		t.Error("found a map for A-2")
	}
}

func TestParseSurfaceMapRefuses(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{
		"unknown header key": "colour = \"red\"\n",
		"bad epic":           "epic = ORBIT\n",
		"bad tickets":        "tickets = \"ORBIT-1\"\n",
		"no equals":          "tickets\n",
	} {
		if _, err := ParseSurfaceMap([]byte(text)); err == nil {
			t.Errorf("%s: ParseSurfaceMap(%q) = nil error", name, text)
		}
	}
	if _, err := ParseSurfaces([]byte("tickets = [\"A-1\"]\n")); err == nil {
		t.Error("ParseSurfaces took a kept map's tickets")
	}
}

func TestReadSurfaceMapsNamesABrokenFile(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	writeText(t, filepath.Join(repo, SurfaceMapDir, "bad.toml"), "nonsense")
	if _, err := ReadSurfaceMaps(repo); err == nil || !strings.Contains(err.Error(), "bad.toml") {
		t.Errorf("err = %v, want it to name bad.toml", err)
	}
}
