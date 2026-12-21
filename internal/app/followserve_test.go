package app

import (
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

func TestNamedFillsFollowEvery(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeServers(t, home, "[servers.team]\naddr = \"127.0.0.1:7766\"\nfollow_every = \"5m\"\n")
	o, _, err := named(cli.ServeOptions{Server: "team"}, home)
	if err != nil || o.FollowEvery != 5*time.Minute {
		t.Fatalf("named = %+v, %v; want the server's follow_every", o, err)
	}
	o, _, err = named(cli.ServeOptions{Server: "team", FollowEvery: time.Hour}, home)
	if err != nil || o.FollowEvery != time.Hour {
		t.Fatalf("named with --follow-every = %+v, %v; want the flag's", o, err)
	}
}

func TestFollowEveryDefault(t *testing.T) {
	t.Parallel()
	if got := followEvery(cli.ServeOptions{}); got != 30*time.Minute {
		t.Errorf("followEvery with none set = %v; want 30 minutes", got)
	}
	if got := followEvery(cli.ServeOptions{FollowEvery: time.Minute}); got != time.Minute {
		t.Errorf("followEvery = %v; want the server's own", got)
	}
}

// The server reads followed documents at its interval until stopped.
func TestStartFollowingReadsUntilStopped(t *testing.T) {
	t.Parallel()
	b, _, _, f := followFixture(t)
	// A failed read on record shows whether the server's first read ran.
	if err := b.st.RecordFollowRead(t.Context(), f.ID, store.FollowRead{Error: "an earlier read failed"}); err != nil {
		t.Fatal(err)
	}
	stop := b.startFollowing(t.Context(), time.Hour)
	stop()
	if got := onlyFollowed(t, b); got.CheckedAt == nil || got.Error != "" {
		t.Errorf("Following = %+v; want it read when the server started", got)
	}
}

// Stopping while the first read waits its turn lets that read finish
// rather than cutting it short.
func TestStopFollowingLetsTheReadInProgressFinish(t *testing.T) {
	t.Parallel()
	b, _, _, f := followFixture(t)
	if err := b.st.RecordFollowRead(t.Context(), f.ID, store.FollowRead{Error: "an earlier read failed"}); err != nil {
		t.Fatal(err)
	}
	b.followMu.Lock()
	following := b.follow(t.Context(), time.Hour)
	// Ask it to stop while the read is held, then let the read run.
	following.ask()
	b.followMu.Unlock()
	following.stop()
	if got := onlyFollowed(t, b); got.Error != "" {
		t.Errorf("Following = %+v; want the read in progress to finish", got)
	}
}
