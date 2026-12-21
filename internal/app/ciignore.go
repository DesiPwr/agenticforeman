package app

import (
	"slices"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
)

// ciIgnore are the checks a run's CI verdicts leave out: the pack's [ci]
// ignore, then the project's, each once.
func ciIgnore(o cli.RunOptions, p pack.Pack) []string {
	return onceEach(p.CI.Ignore, o.CIIgnore)
}

// ciLocalOnly are the checks the repo runs only locally or by hand: the
// pack's [ci] local_only, then the project's, each once.
func ciLocalOnly(o cli.RunOptions, p pack.Pack) []string {
	return onceEach(p.CI.LocalOnly, o.CILocalOnly)
}

func onceEach(lists ...[]string) []string {
	var out []string
	for _, name := range slices.Concat(lists...) {
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}
