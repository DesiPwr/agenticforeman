package pack

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A recipe names which of its in-stack checks prepare the stack, so afm
// runs them again on every new stack instead of reusing an earlier result
// ; each must be one of its checks.
func TestLoadReadsARecipesSetupChecks(t *testing.T) {
	head := "[tracker]\nkind = \"linear\"\nteam = \"J\"\n[stacks.a]\nrepo = \"o/r\"\ncompose = [\"c.yaml\"]\nimage = \"x\"\n"
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, FileName), head+"checks = [\"afm-dp-setup\", \"afm-dp-targeted\"]\nsetup_checks = [\"afm-dp-setup\"]\n")
	p, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := p.Stacks[0].SetupChecks; !slices.Equal(got, []string{"afm-dp-setup"}) {
		t.Errorf("SetupChecks = %q, want [afm-dp-setup]", got)
	}

	dir = t.TempDir()
	writeFile(t, filepath.Join(dir, FileName), head+"checks = [\"afm-dp-targeted\"]\nsetup_checks = [\"afm-dp-setup\"]\n")
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "setup_checks") {
		t.Errorf("Load = %v, want an error saying a setup check is not one of the checks", err)
	}
}
