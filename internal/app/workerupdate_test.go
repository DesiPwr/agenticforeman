package app

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/release"
)

// A worker whose own GitHub login cannot read afm's repo says so in the
// reason it takes no work, naming the setting that fixes it; one with the
// setting names the account that was refused.
func TestWorkerUpdateSaysItsLoginCannotReadTheAFMRepo(t *testing.T) {
	refused := fmt.Errorf("v0.2.0 (abc): read CI runs: o/afm: %w: GraphQL: Could not resolve to a Repository", release.ErrRepoUnreadable)
	tests := []struct {
		name string
		o    cli.WorkerConnectOptions
		err  error
		want []string
	}{
		{"own login refused", cli.WorkerConnectOptions{GitHubRepo: "o/afm"}, refused,
			[]string{"could not read the afm repo o/afm with this machine's GitHub login", "--afm-gh-user", "Could not resolve"}},
		{"afm account refused", cli.WorkerConnectOptions{GitHubRepo: "o/afm", AFMGHUser: "me"}, refused,
			[]string{"could not read the afm repo o/afm as gh account me", "--afm-gh-user"}},
		{"other failure", cli.WorkerConnectOptions{GitHubRepo: "o/afm"}, errors.New("build v0.2.0: boom"),
			[]string{"build v0.2.0: boom"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := updateFailure(tt.o, tt.err)
			if !errors.Is(got, tt.err) {
				t.Errorf("%v does not wrap the update's error", got)
			}
			for _, w := range tt.want {
				if !strings.Contains(got.Error(), w) {
					t.Errorf("%q does not say %q", got, w)
				}
			}
		})
	}
	if got := updateFailure(cli.WorkerConnectOptions{}, errors.New("x")); strings.Contains(got.Error(), "--afm-gh-user") {
		t.Errorf("a failure that is not a refusal names the setting: %v", got)
	}
}
