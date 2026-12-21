package pack

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A recipe's builder_deny are the commands its repo's builders and QA are
// refused, such as the Terraform targets that change real infrastructure.
func TestLoadReadsARecipesBuilderDeny(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, FileName), "[tracker]\nkind = \"linear\"\nteam = \"J\"\n"+
		"[stacks.tf]\nrepo = \"o/devops-tf\"\ncompose = [\"c.yaml\"]\n"+
		"builder_deny = [\"Bash(make plan*)\", \"Bash(make apply*)\", \"Bash(terragrunt *)\", \"Bash(aws *)\"]\n")
	p, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := []string{"Bash(make plan*)", "Bash(make apply*)", "Bash(terragrunt *)", "Bash(aws *)"}
	if !slices.Equal(p.Stacks[0].BuilderDeny, want) {
		t.Errorf("BuilderDeny = %q, want %q", p.Stacks[0].BuilderDeny, want)
	}
}

func TestLoadRefusesABadBuilderDeny(t *testing.T) {
	for _, bad := range []string{`"make plan"`, `""`, `"Bash(make plan, make apply)"`, `"Bash()"`, `"Read"`} {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, FileName), "[tracker]\nkind = \"linear\"\nteam = \"J\"\n"+
			"[stacks.tf]\nrepo = \"o/r\"\ncompose = [\"c.yaml\"]\nbuilder_deny = ["+bad+"]\n")
		if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "builder_deny") {
			t.Errorf("builder_deny %s: Load = %v, want an error naming builder_deny", bad, err)
		}
	}
}
