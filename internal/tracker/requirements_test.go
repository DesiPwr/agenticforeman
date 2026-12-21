package tracker

import (
	"slices"
	"testing"
)

func TestRequirementsItems(t *testing.T) {
	t.Parallel()
	desc := "Intro.\n\n## Acceptance criteria\n\n* A\n\n## Requirements\n\n* gap@v1.2#7.s9\n- gap@v1.2#7.s10: the reset\n\n## Notes\n\n* not a clause\n"
	if got, want := RequirementsItems(desc), []string{"gap@v1.2#7.s9", "gap@v1.2#7.s10"}; !slices.Equal(got, want) {
		t.Errorf("RequirementsItems = %q, want %q", got, want)
	}
}

func TestEditRequirements(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		desc string
		e    RequirementsEdit
		want string
	}{
		{name: "adds after the last clause, keeping what follows",
			desc: "## Acceptance criteria\n\n* A\n\n## Requirements\n\n* x@v1#1.s1\n\n## Notes\n\nkept\n",
			e:    RequirementsEdit{Add: []string{"x@v1#1.s2", "x@v1#1.s1"}},
			want: "## Acceptance criteria\n\n* A\n\n## Requirements\n\n* x@v1#1.s1\n* x@v1#1.s2\n\n## Notes\n\nkept\n"},
		{name: "removes a clause and keeps the rest",
			desc: "## Acceptance criteria\n\n* A\n\n## Requirements\n\n* x@v1#1.s1\n* x@v1#1.s2\n",
			e:    RequirementsEdit{Remove: []string{"x@v1#1.s1"}},
			want: "## Acceptance criteria\n\n* A\n\n## Requirements\n\n* x@v1#1.s2\n"},
		{name: "a ticket with no section gains one",
			desc: "## Acceptance criteria\n\n* A\n",
			e:    RequirementsEdit{Add: []string{"x@v1#1.s1"}},
			want: "## Acceptance criteria\n\n* A\n\n## Requirements\n\n* x@v1#1.s1\n"},
		{name: "an empty section gains its first clause",
			desc: "## Requirements\n\n## Notes\n",
			e:    RequirementsEdit{Add: []string{"x@v1#1.s1"}},
			want: "## Requirements\n\n* x@v1#1.s1\n\n## Notes\n"},
		{name: "removing a clause it lacks changes nothing",
			desc: "## Acceptance criteria\n\n* A\n",
			e:    RequirementsEdit{Remove: []string{"x@v1#1.s1"}},
			want: "## Acceptance criteria\n\n* A\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := EditRequirements(tt.desc, tt.e); got != tt.want {
				t.Errorf("EditRequirements =\n%q\nwant\n%q", got, tt.want)
			}
		})
	}
}

func TestReplaceRequirements(t *testing.T) {
	t.Parallel()
	desc := "## Acceptance criteria\n\n* A\n\n## Requirements\n\n* a\n* b\n\n## Notes\n\nkept\n"
	want := "## Acceptance criteria\n\n* A\n\n## Requirements\n\n* b\n* c\n\n## Notes\n\nkept\n"
	if got := ReplaceRequirements(desc, []string{"b", "c"}); got != want {
		t.Errorf("ReplaceRequirements =\n%q\nwant\n%q", got, want)
	}
}

func TestCheckRequirementsEdited(t *testing.T) {
	t.Parallel()
	e := RequirementsEdit{Add: []string{"a"}, Remove: []string{"b"}}
	if err := CheckRequirementsEdited([]string{"a"}, e); err != nil {
		t.Errorf("edited: %v", err)
	}
	for _, items := range [][]string{{}, {"a", "b"}} {
		if err := CheckRequirementsEdited(items, e); err == nil {
			t.Errorf("%q: want an error", items)
		}
	}
}
