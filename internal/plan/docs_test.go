package plan

import (
	"strings"
	"testing"
)

func TestDocsOnlyPaths(t *testing.T) {
	t.Parallel()
	cases := []struct {
		paths []string
		want  bool
	}{
		{[]string{"docs/postman/orbit.postman_collection.json"}, true},
		{[]string{"postman/**"}, true},
		{[]string{"api.postman_collection.json"}, true},
		{[]string{"docs/**"}, true},
		{[]string{"CLAUDE.md", "README.md", "services/README.md"}, true},
		{[]string{"design/payments.md"}, true},
		{[]string{"docs/**", "internal/api/**"}, false},
		{[]string{"internal/api/**"}, false},
		{[]string{"internal/api/handler.go"}, false},
		{[]string{"README", "CHANGELOG"}, true},
		{[]string{"changelog.go"}, false},
		{[]string{"internal/readme_parser.go"}, false},
		{[]string{"contributing.go"}, false},
		{[]string{"cmd/doc/main.go"}, false},
		{[]string{"internal/docs/handler.go"}, false},
		{[]string{"internal/postman/client.go"}, false},
		{[]string{"internal/docs/**"}, false},
		{nil, false},
	}
	for _, c := range cases {
		if got := DocsOnly(c.paths); got != c.want {
			t.Errorf("DocsOnly(%q) = %v, want %v", c.paths, got, c.want)
		}
	}
}

func TestSurfaceExclusive(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		s    Surface
		want bool
	}{
		{"code alone holds nobody (DEV-376)", Surface{Name: "api", Paths: []string{"internal/api/**"}}, false},
		{"a design", Surface{Name: "api", Paths: []string{"internal/api/**"}, Design: true}, true},
		{"additive", Surface{Name: "tests", Paths: []string{"tests/**"}, Additive: true}, false},
		{"docs by paths", Surface{Name: "docs.postman", Paths: []string{"docs/postman/**"}}, false},
		{"docs by option", Surface{Name: "api-spec", Paths: []string{"spec/openapi.yaml"}, Docs: true}, false},
	}
	for _, c := range cases {
		if got := c.s.Exclusive(); got != c.want {
			t.Errorf("%s: Exclusive() = %v, want %v", c.name, got, c.want)
		}
	}
}

// The store keeps a docs surface as one several tickets may hold, so a
// lease on it never makes a grant wait.
func TestStoredDocsSurfaceAllowsSeveralHolders(t *testing.T) {
	t.Parallel()
	if sf := storedSurface(7, Surface{Name: "docs.postman", Paths: []string{"docs/postman/**"}}); !sf.Additive || sf.RunID != 7 {
		t.Errorf("stored %+v, want run 7's docs.postman kept additive", sf)
	}
	if sf := storedSurface(7, Surface{Name: "api", Paths: []string{"internal/api/**"}, Design: true}); sf.Additive {
		t.Errorf("stored %+v, want the design surface held alone", sf)
	}
}

// The 6 Dec ORBIT case: two tickets producing the shared Postman collection
// are no conflict set, but two producing a code surface still are.
func TestDocsSurfaceMakesNoConflictSet(t *testing.T) {
	t.Parallel()
	surfaces := []Surface{
		{Name: "docs.postman", Paths: []string{"docs/postman/**"}},
		{Name: "api-spec", Paths: []string{"spec/openapi.yaml"}, Docs: true},
		{Name: "orbit.chargeback", Paths: []string{"internal/chargeback/**"}, Design: true},
	}
	p := Derive(surfaces, []Ticket{
		{Key: "XY-4067", Produces: []string{"docs.postman", "api-spec", "orbit.chargeback"}},
		{Key: "XY-4073", Produces: []string{"docs.postman", "api-spec", "orbit.chargeback"}},
	}, nil)
	if len(p.ConflictSets) != 1 || p.ConflictSets[0].Surface != "orbit.chargeback" {
		t.Errorf("conflict sets = %+v, want only orbit.chargeback", p.ConflictSets)
	}
}

// A plan approved before docs surfaces were known keeps its conflict set on
// the Postman collection; read now, it no longer keeps the tickets apart.
func TestSharedIgnoresASavedDocsConflictSet(t *testing.T) {
	t.Parallel()
	p := Plan{
		Surfaces: []Surface{
			{Name: "docs.postman", Paths: []string{"docs/postman/**"}},
			{Name: "api", Paths: []string{"internal/api/**"}, Design: true},
			{Name: "web", Paths: []string{"web/**"}},
		},
		ConflictSets: []ConflictSet{
			{Surface: "docs.postman", Tickets: []string{"XY-4067", "XY-4073"}},
			{Surface: "api", Tickets: []string{"XY-4067", "XY-4068"}},
			{Surface: "web", Tickets: []string{"XY-4067", "XY-4069"}},
		},
	}
	if s, ok := p.Shared("XY-4067", "XY-4073"); ok {
		t.Errorf("Shared = %q, want none: docs.postman is documentation", s)
	}
	// A set saved by an older afm on a surface that is no design holds
	// nobody apart now.
	if s, ok := p.Shared("XY-4067", "XY-4069"); ok {
		t.Errorf("Shared = %q, want none: web is only shared files", s)
	}
	if s, ok := p.Shared("XY-4067", "XY-4068"); !ok || s != "api" {
		t.Errorf("Shared = %q, %v; want api", s, ok)
	}
}

func TestMergesAfter(t *testing.T) {
	t.Parallel()
	p := Derive([]Surface{{Name: "orbit.chargeback", Paths: []string{"internal/chargeback/**"}}}, []Ticket{
		{Key: "XY-4067", Consumes: []string{"orbit.chargeback"}, DependsOn: []string{"XY-4060"}},
		{Key: "XY-4073", Produces: []string{"orbit.chargeback"}},
		{Key: "XY-4060"},
	}, map[string]bool{"orbit.chargeback": true})
	if got := p.MergesAfter("XY-4067"); len(got) != 2 || got[0] != "XY-4060" || got[1] != "XY-4073" {
		t.Errorf("MergesAfter(XY-4067) = %v, want [XY-4060 XY-4073]", got)
	}
	if got := p.MergesAfter("XY-4073"); len(got) != 0 {
		t.Errorf("MergesAfter(XY-4073) = %v, want none", got)
	}
}

func TestSurfaceMapReadsAndWritesDocs(t *testing.T) {
	t.Parallel()
	in := "[surface.\"api-spec\"]\npaths = [\"spec/openapi.yaml\"]\ndocs = true\n"
	got, err := ParseSurfaces([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !got[0].Docs {
		t.Fatalf("parsed %+v, want api-spec marked docs", got)
	}
	if out := FormatSurfaces(got); !strings.Contains(out, "docs = true") {
		t.Errorf("formatted %q, want docs = true", out)
	}
}
