package app

import (
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
)

func TestCIIgnoreIsThePacksThenTheProjects(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		pack    []string
		project []string
		want    []string
	}{
		{name: "neither"},
		{name: "pack only", pack: []string{"Vercel"}, want: []string{"Vercel"}},
		{name: "project only", project: []string{"docs / preview"}, want: []string{"docs / preview"}},
		{name: "both, each once", pack: []string{"Vercel", "lint"}, project: []string{"lint", "docs / preview"},
			want: []string{"Vercel", "lint", "docs / preview"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ciIgnore(cli.RunOptions{CIIgnore: tt.project}, pack.Pack{CI: pack.CI{Ignore: tt.pack}})
			if !slices.Equal(got, tt.want) {
				t.Errorf("ciIgnore = %q, want %q", got, tt.want)
			}
		})
	}
}
