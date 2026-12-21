package tracker

import (
	"slices"
	"testing"
)

func TestRecoverCriteria(t *testing.T) {
	tests := []struct {
		name, desc string
		want       []string
	}{
		{name: "under the heading", desc: "## Acceptance criteria\n\n* Sums\n", want: []string{"Sums"}},
		{name: "a list elsewhere", desc: "Covers the cart.\n\n- Holds items\n- Holds coupons\n", want: []string{"Holds items", "Holds coupons"}},
		{name: "not the requirements list", desc: "## Requirements\n\n* shop@v1.0#1.s1\n\n## Notes\n\n* Keep it small\n", want: []string{"Keep it small"}},
		{name: "prose only", desc: "Make the cart work.", want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := RecoverCriteria(tt.desc); !slices.Equal(got, tt.want) {
				t.Errorf("RecoverCriteria() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCriteria(t *testing.T) {
	tests := []struct {
		name string
		desc string
		want string
	}{
		{name: "section to the end", desc: "Intro.\n\n## Acceptance criteria\n\n* One\n* Two\n", want: "* One\n* Two"},
		{name: "section up to the next heading", desc: "## Acceptance criteria\n- One\n\n## Notes\nnot criteria", want: "- One"},
		{name: "windows line endings", desc: "## Acceptance criteria\r\n\r\n* One\r\n", want: "* One"},
		{name: "no criteria", desc: "Just prose.", want: ""},
		{name: "heading without a list", desc: "## Acceptance criteria\n\nTBD", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Criteria(tt.desc); got != tt.want {
				t.Errorf("Criteria() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestReplaceCriteria(t *testing.T) {
	tests := []struct {
		name, desc, criteria, want string
	}{
		{name: "section to the end", desc: "Intro.\n\n## Acceptance criteria\n\n* One\n* Two\n", criteria: "* One\n* Three",
			want: "Intro.\n\n## Acceptance criteria\n\n* One\n* Three\n"},
		{name: "keeps the sections after it", desc: "## Acceptance criteria\n- One\n\n## Notes\nkept", criteria: "- Two",
			want: "## Acceptance criteria\n\n- Two\n\n## Notes\nkept"},
		{name: "no section adds one", desc: "Just prose.", criteria: "* One",
			want: "Just prose.\n\n## Acceptance criteria\n\n* One\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ReplaceCriteria(tt.desc, tt.criteria)
			if got != tt.want {
				t.Errorf("ReplaceCriteria() = %q, want %q", got, tt.want)
			}
			if Criteria(got) != tt.criteria {
				t.Errorf("Criteria(ReplaceCriteria()) = %q, want %q", Criteria(got), tt.criteria)
			}
		})
	}
}

func TestNarrative(t *testing.T) {
	tests := []struct{ name, desc, want string }{
		{name: "afm's sections out", desc: "Repo: api\n\n## Story\n\nAs a buyer.\n\n## Acceptance criteria\n\n* One\n\n## Requirements\n\n* prd@v1#1.s1\n",
			want: "Repo: api\n\n## Story\n\nAs a buyer."},
		{name: "a section after them kept", desc: "## Requirements\n\n* x\n\n## Notes\nKeep.", want: "## Notes\nKeep."},
		{name: "nothing else", desc: "## Acceptance criteria\n\n* One\n", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Narrative(tt.desc); got != tt.want {
				t.Errorf("Narrative() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestWithoutCriteria(t *testing.T) {
	tests := []struct{ name, desc, want string }{
		{name: "section to the end", desc: "Intro.\n\n## Acceptance criteria\n\n* One\n", want: "Intro."},
		{name: "section before another", desc: "Intro.\n\n## Acceptance criteria\n- One\n\n## Notes\nKeep.", want: "Intro.\n\n## Notes\nKeep."},
		{name: "no criteria", desc: "Just prose.\n", want: "Just prose."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := WithoutCriteria(tt.desc); got != tt.want {
				t.Errorf("WithoutCriteria() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAddsNothing(t *testing.T) {
	old := "* Steps have exactly at, kind, title and detail\n* Oldest first\n  across runs"
	tests := []struct {
		name, criteria string
		want           bool
	}{
		{name: "same", criteria: old, want: true},
		{name: "drops one", criteria: "- Oldest first across runs", want: true},
		{name: "rewords one", criteria: "* Steps have at, kind, title, detail and actor\n* Oldest first across runs", want: false},
		{name: "adds one", criteria: old + "\n* Each step names who did it", want: false},
		{name: "empty", criteria: "", want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := AddsNothing(old, tt.criteria); got != tt.want {
				t.Errorf("AddsNothing() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestSectionItems(t *testing.T) {
	got := SectionItems("* Sums\n  in cents\n1. Rounds")
	if want := []string{"Sums in cents", "Rounds"}; !slices.Equal(got, want) {
		t.Errorf("SectionItems = %q, want %q", got, want)
	}
}
