package pack

import (
	"path/filepath"
	"slices"
	"testing"
)

// A setup step may say how afm checks it is done and how afm may do it, so
// afm setup reports it as done or missing rather than only listing it.
func TestLoadReadsSetupChecksAndFixes(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, FileName), "[tracker]\nkind = \"linear\"\nteam = \"J\"\n"+
		"[[setup]]\nname = \"tool\"\ncheck = \"command -v tool\"\nfix = \"brew install tool\"\n"+
		"[[setup]]\nname = \"login\"\ninstructions = \"Log in to the portal.\"\ncheck = \"test -f ~/.portal\"\n")
	p, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := []Step{
		{Name: "tool", Check: "command -v tool", Fix: "brew install tool"},
		{Name: "login", Instructions: "Log in to the portal.", Check: "test -f ~/.portal"},
	}
	if !slices.Equal(p.Setup, want) {
		t.Errorf("Setup = %+v, want %+v", p.Setup, want)
	}
}

// A step may name what afm checks itself: a variable in the
// server's environment, a path, or a Docker image on this machine. Any of
// them is a check, so the step needs no instructions and may have a fix.
func TestLoadReadsSetupEnvPathAndImageChecks(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, FileName), "[tracker]\nkind = \"linear\"\nteam = \"J\"\n"+
		"[[setup]]\nname = \"token\"\nenv = \"TRACKER_TOKEN\"\n"+
		"[[setup]]\nname = \"plugins\"\npath = \"~/plugins\"\n"+
		"[[setup]]\nname = \"runner\"\nimage = \"acme/runner\"\nfix = \"make runner\"\n")
	p, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := []Step{
		{Name: "token", Env: "TRACKER_TOKEN"},
		{Name: "plugins", Path: "~/plugins"},
		{Name: "runner", Image: "acme/runner", Fix: "make runner"},
	}
	if !slices.Equal(p.Setup, want) {
		t.Errorf("Setup = %+v, want %+v", p.Setup, want)
	}
	if !want[0].Checked() || (Step{Name: "todo", Instructions: "Do it."}).Checked() {
		t.Error("Checked: want true for a step with env and false for one with instructions only")
	}
}
