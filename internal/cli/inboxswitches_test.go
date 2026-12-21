package cli

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// switchingFeed is a server with a feed and the Setup screen's switches,
// which a test flips as the operator does in Setup.
type switchingFeed struct {
	*changingFeed
	mu sync.Mutex
	on map[string]bool
}

func (f *switchingFeed) Switches(context.Context) ([]api.Switch, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]api.Switch, 0, len(api.SwitchDefs))
	for _, d := range api.SwitchDefs {
		on, set := f.on[d.Name]
		out = append(out, d.Switch(on, set, "ann", nil))
	}
	return out, nil
}

func (f *switchingFeed) flip(name string, on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.on[name] = on
}

func (f *switchingFeed) SetSwitch(_ context.Context, name string, on bool, _ string) (api.Switch, error) {
	f.flip(name, on)
	d, err := api.SwitchDefOf(name)
	return d.Switch(on, true, "ann", nil), err
}

func (*switchingFeed) Connections(context.Context) ([]api.Connection, error) { return nil, nil }

// The fake is a Setup backend, as afm serve's is.
var _ api.SetupBackend = (*switchingFeed)(nil)

func (*switchingFeed) InspectRepo(context.Context, string) (api.RepoInspection, error) {
	return api.RepoInspection{}, nil
}

func (*switchingFeed) Capacity(context.Context) (api.Capacity, error) { return api.Capacity{}, nil }

func newSwitchingFeed(before int, first, second api.Feed) *switchingFeed {
	return &switchingFeed{changingFeed: &changingFeed{apiBackend: &apiBackend{}, before: before, first: first, second: second}, on: map[string]bool{}}
}

// afm inbox says, after the feed, whether automatic merging and reaching
// the operator when away are on, so the operator's Claude session acts on
// the switches the operator set in Setup (docs/operator-session.md).
func TestInboxSaysTheMergeAndAwaySwitches(t *testing.T) {
	b := newSwitchingFeed(100, askFeed, askFeed)
	b.flip(api.SwitchMerge, true)
	for _, args := range [][]string{{"inbox"}, {"inbox", "--wait"}} {
		a, stdout, stderr := apiApp(t, b)
		if code := a.Run(context.Background(), args); code != exitOK {
			t.Fatalf("%v: exit %d: %s", args, code, stderr.String())
		}
		out := stdout.String()
		want := "\nSwitches\nautomatic merging: on; reach you when away: off\n"
		if !strings.Contains(out, want) {
			t.Errorf("afm %s printed:\n%s\nwant %q", strings.Join(args, " "), out, want)
		}
	}
}

// A server with no switches to read, such as an older one, prints the feed
// alone.
func TestInboxWithoutSwitchesPrintsTheFeedAlone(t *testing.T) {
	a, stdout, stderr := apiApp(t, &changingFeed{apiBackend: &apiBackend{}, before: 100, first: askFeed})
	if code := a.Run(context.Background(), []string{"inbox"}); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	if out := stdout.String(); strings.Contains(out, "Switches") || !strings.Contains(out, "Which db?") {
		t.Errorf("afm inbox printed:\n%s\nwant the feed and no switches", out)
	}
}

// Flipping a switch wakes afm inbox --wait as a new item does, so a session
// waiting in the background starts or stops merging without asking as soon
// as the operator says so.
func TestInboxWaitWakesWhenASwitchFlips(t *testing.T) {
	b := newSwitchingFeed(1000, quietFeed, quietFeed)
	a, stdout, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"inbox", "--wait"}); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	mark := markOf(t, stdout.String())
	b.flip(api.SwitchAway, true)
	a, stdout, stderr = apiApp(t, b)
	// A wait that never wakes fails here rather than hanging the package.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if code := a.Run(ctx, []string{"inbox", "--wait", "--since", mark, "--every", "1ms"}); code != exitOK {
		t.Fatalf("exit %d: %s; the flip did not wake the wait", code, stderr.String())
	}
	out := stdout.String()
	if markOf(t, out) == mark || !strings.Contains(out, "reach you when away: on") {
		t.Errorf("afm inbox --wait --since printed:\n%s\nwant a new mark and away on", out)
	}
}
