package testcmd

import "testing"

func TestParse(t *testing.T) {
	tests := []struct {
		name, in string
		ok       bool
	}{
		{"go", "go test -run {test} {package}", true},
		{"package first", "go test {package} -run {test}", true},
		{"extra flag", "go test -count=1 -run {test} {package}", true},
		{"empty", "", false},
		{"no test", "go test {package}", false},
		{"no package", "go test -run {test}", false},
		{"two tests", "go test -run {test} {test} {package}", false},
		{"placeholder first", "{test} {package}", false},
		{"placeholder inside a word", "go test -run={test} {package}", false},
		{"shell operator", "go test -run {test} {package} && rm x", false},
		{"pipe", "go test -run {test} {package} | tee out", false},
		{"redirect", "go test -run {test} {package} >out", false},
		{"pattern star", "go * {test} {package}", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse(tt.in)
			if (err == nil) != tt.ok {
				t.Errorf("Parse(%q) err = %v, want ok %v", tt.in, err, tt.ok)
			}
		})
	}
}

func TestPrefixAndExample(t *testing.T) {
	tm, err := Parse("go test -run {test} {package}")
	if err != nil {
		t.Fatal(err)
	}
	if got := tm.Prefix(); got != "go test -run" {
		t.Errorf("Prefix = %q", got)
	}
	if got := tm.Example(); got != "go test -run <test> <package>" {
		t.Errorf("Example = %q", got)
	}
	if got := tm.String(); got != "go test -run {test} {package}" {
		t.Errorf("String = %q", got)
	}
}

func TestCheck(t *testing.T) {
	tm, err := Parse("go test -run {test} {package}")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, cmd string
		covers    bool
		ok        bool
	}{
		{"plain", "go test -run TestCheck ./internal/testcmd", true, true},
		{"anchored", "go test -run ^TestCheck$ ./internal/testcmd", true, true},
		{"subtest", "go test -run TestCheck/plain ./internal/testcmd", true, true},
		{"single quoted", "go test -run '^TestA$|^TestB$' ./internal/testcmd", true, true},
		{"double quoted", `go test -run "^TestA$|^TestB$" ./internal/testcmd`, true, true},
		{"spaces", "  go  test   -run TestCheck ./internal/testcmd  ", true, true},
		{"all packages", "go test -run TestCheck ./...", true, true},
		{"module path", "go test -run TestCheck github.com/o/r/internal/x", true, true},
		{"other command", "make test", false, false},
		{"other go test", "go test ./...", false, false},
		{"output file", "go test -run TestCheck -o /tmp/x ./internal/testcmd", true, false},
		{"flag as package", "go test -run TestCheck -coverprofile=c.out", true, false},
		{"exec", "go test -run TestCheck -exec rm ./internal/testcmd", true, false},
		{"extra word", "go test -run TestCheck ./a ./b", true, false},
		{"and", "go test -run TestCheck ./a && rm -rf x", true, false},
		{"semicolon", "go test -run TestCheck ./a;rm x", true, false},
		{"redirect", "go test -run TestCheck ./a >out", true, false},
		{"pipe unquoted", "go test -run TestA|TestB ./a", true, false},
		{"substitution", "go test -run $(rm x) ./a", true, false},
		{"variable", "go test -run $HOME ./a", true, false},
		{"backtick in double quotes", "go test -run \"`rm x`\" ./a", true, false},
		{"dollar in double quotes", `go test -run "$(rm x)" ./a`, true, false},
		{"unclosed quote", "go test -run 'TestA ./a", true, false},
		{"test is a flag", "go test -run -exec ./a", true, false},
		{"missing package", "go test -run TestCheck", true, false},
		{"newline", "go test -run TestCheck ./a\nrm x", true, false},
		{"package with quote", "go test -run TestCheck './a'", true, false},
		{"package glob", "go test -run TestCheck ./*", true, false},
		{"args", "go test -run TestCheck ./a -args -test.coverprofile=x", true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tm.Covers(tt.cmd); got != tt.covers {
				t.Errorf("Covers(%q) = %v, want %v", tt.cmd, got, tt.covers)
			}
			if !tt.covers {
				return
			}
			err := tm.Check(tt.cmd)
			if (err == nil) != tt.ok {
				t.Errorf("Check(%q) err = %v, want ok %v", tt.cmd, err, tt.ok)
			}
		})
	}
}

func TestCheckPlaceholderOrder(t *testing.T) {
	tm, err := Parse("go test {package} -count=1 -run {test}")
	if err != nil {
		t.Fatal(err)
	}
	if err := tm.Check("go test ./a -count=1 -run TestX"); err != nil {
		t.Errorf("Check: %v", err)
	}
	if err := tm.Check("go test ./a -count=2 -run TestX"); err == nil {
		t.Error("Check let a changed literal word through")
	}
}

func TestFill(t *testing.T) {
	tmpl, err := Parse("go -C tests/integration test -tags=integration -run {test} {package}")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, test, pkg, want string
		wantErr               bool
	}{
		{name: "plain", test: "TestLogin", pkg: "./convoy/...", want: "go -C tests/integration test -tags=integration -run 'TestLogin' ./convoy/..."},
		{name: "anchored with a subtest", test: "^TestLogin$/bad_password", pkg: "./api",
			want: "go -C tests/integration test -tags=integration -run '^TestLogin$/bad_password' ./api"},
		{name: "a quote in the test", test: "Test'; rm -rf /'", pkg: "./api", wantErr: true},
		{name: "a flag for a test", test: "-exec=sh", pkg: "./api", wantErr: true},
		{name: "no test", test: "", pkg: "./api", wantErr: true},
		{name: "a flag for a package", test: "TestX", pkg: "-o=/tmp/x", wantErr: true},
		{name: "shell in the package", test: "TestX", pkg: "./api;id", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { checkFill(t, tmpl, tt.test, tt.pkg, tt.want, tt.wantErr) })
	}
	if _, err := (Template{}).Fill("TestX", "./x"); err == nil {
		t.Error("Fill with no template succeeded")
	}
}

// checkFill fills tmpl and checks the command, which Check must also pass.
func checkFill(t *testing.T, tmpl Template, test, pkg, want string, wantErr bool) {
	t.Helper()
	got, err := tmpl.Fill(test, pkg)
	if (err != nil) != wantErr {
		t.Fatalf("Fill err = %v, want error %v", err, wantErr)
	}
	if got != want {
		t.Errorf("Fill = %q, want %q", got, want)
	}
	if err != nil {
		return
	}
	if err := tmpl.Check(got); err != nil {
		t.Errorf("the filled command fails Check: %v", err)
	}
}
