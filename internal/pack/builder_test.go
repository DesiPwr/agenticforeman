package pack

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLoadReadsBuilderTools(t *testing.T) {
	tests := []struct {
		body    string
		want    []string
		wantErr string
	}{
		{body: "", want: nil},
		{body: "[build]\nbuilder_tools = [\"mcp__postgres-stage__query\"]\n", want: []string{"mcp__postgres-stage__query"}},
		{body: "[build]\nbuilder_tools = [\"mcp__pg__query\", \"Bash(psql --version)\"]\n", want: []string{"mcp__pg__query", "Bash(psql --version)"}},
		{body: "[build]\nbuilder_tools = [\"Write\"]\n", wantErr: `builder_tools "Write"`},
		{body: "[build]\nbuilder_tools = [\"Bash\"]\n", wantErr: "builder_tools"},
		{body: "[build]\nbuilder_tools = [\"Edit(src/**)\"]\n", wantErr: "builder_tools"},
		{body: "[build]\nbuilder_tools = [\"WebFetch\"]\n", wantErr: "builder_tools"},
		// A whole server would give the builder every one of its tools.
		{body: "[build]\nbuilder_tools = [\"mcp__postgres-stage\"]\n", wantErr: "every tool"},
		{body: "[build]\nbuilder_tools = [\"mcp__pg__*\"]\n", wantErr: "every tool"},
		{body: "[build]\nbuilder_tools = [\"mcp__afm__send\"]\n", wantErr: "afm's own"},
		{body: "[build]\nbuilder_tools = [\"mcp__pg__execute_sql\"]\n", wantErr: "writes"},
		{body: "[build]\nbuilder_tools = [\"mcp__pg__insert_row\"]\n", wantErr: "writes"},
		{body: "[build]\nbuilder_tools = [\"mcp__github__push_files\"]\n", wantErr: "writes"},
		{body: "[build]\nbuilder_tools = [\"mcp__github__merge_pull_request\"]\n", wantErr: "writes"},
		{body: "[build]\nbuilder_tools = [\"mcp__filesystem__move_file\"]\n", wantErr: "writes"},
		{body: "[build]\nbuilder_tools = [\"mcp__filesystem__renameFile\"]\n", wantErr: "writes"},
		{body: "[build]\nbuilder_tools = [\"mcp__github__add_issue_comment\"]\n", wantErr: "writes"},
		{body: "[build]\nbuilder_tools = [\"mcp__s3__upload_object\"]\n", wantErr: "writes"},
		{body: "[build]\nbuilder_tools = [\"mcp__node__eval\"]\n", wantErr: "writes"},
		{body: "[build]\nbuilder_tools = [\"mcp__term__shell\"]\n", wantErr: "writes"},
		{body: "[build]\nbuilder_tools = [\"mcp__jobs__start_job\"]\n", wantErr: "writes"},
		{body: "[build]\nbuilder_tools = [\"mcp__github__fork_repository\"]\n", wantErr: "writes"},
		{body: "[build]\nbuilder_tools = [\"mcp__github__get_pull_request\", \"mcp__pg__list_tables\", \"mcp__pg__describe_table\", \"mcp__docs__search\"]\n",
			want: []string{"mcp__github__get_pull_request", "mcp__pg__list_tables", "mcp__pg__describe_table", "mcp__docs__search"}},
		{body: "[build]\nbuilder_tools = [\"mcp__pg__query,Write\"]\n", wantErr: "one tool per entry"},
		{body: "[build]\nbuilder_tools = [\"mcp__pg__query Write\"]\n", wantErr: "one tool per entry"},
		{body: "[build]\nbuilder_tools = [\" \"]\n", wantErr: "blank"},
		{body: "[build]\nbuilder_tools = [\"Bash(rm -rf *)\"]\n", wantErr: "Bash(rm -rf *)"},
		{body: "[build]\nbuilder_tools = [\"Bash(git push *)\"]\n", wantErr: "Bash(git push *)"},
		{body: "[build]\nbuilder_tools = [\"Bash(psql *)\", \"Bash(sh -c *)\"]\n", wantErr: "Bash(sh -c *)"},
		{body: "[build]\nbuilder_tools = [\"Bash(*)\"]\n", wantErr: "builder_tools"},
		{body: "[build]\nbuilder_tools = [\"Bash(psql * > out.txt)\"]\n", wantErr: "redirects"},
		{body: "[build]\ntools = [\"mcp__pg__query\"]\n", wantErr: "unknown key"},
	}
	for _, tt := range tests {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, FileName), "[tracker]\nkind = \"linear\"\nteam = \"J\"\n"+tt.body)
		p, err := Load(dir)
		if tt.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("%q: err = %v, want one about %s", tt.body, err, tt.wantErr)
			}
			continue
		}
		if err != nil {
			t.Fatalf("Load %q: %v", tt.body, err)
		}
		if !slices.Equal(p.Build.BuilderTools, tt.want) {
			t.Errorf("%q: builder tools = %q, want %q", tt.body, p.Build.BuilderTools, tt.want)
		}
	}
}

func TestMCPServerNamesTheToolsServer(t *testing.T) {
	t.Parallel()
	tests := []struct{ tool, want string }{
		{"mcp__postgres-stage__query", "postgres-stage"},
		{"mcp__pg__list_tables", "pg"},
		{"Bash(psql --version)", ""},
		{"mcp__pg", ""},
	}
	for _, tt := range tests {
		if got := MCPServer(tt.tool); got != tt.want {
			t.Errorf("MCPServer(%q) = %q, want %q", tt.tool, got, tt.want)
		}
	}
	got := Build{BuilderTools: []string{"mcp__pg__query", "Bash(psql --version)", "mcp__pg__list_tables", "mcp__docs__search"}}.MCPServers()
	if !slices.Equal(got, []string{"docs", "pg"}) {
		t.Errorf("MCPServers = %q, want docs and pg once each", got)
	}
}
