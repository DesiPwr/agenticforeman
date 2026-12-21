package servers

import (
	"strings"
	"testing"
	"time"
)

func TestLoadFollowEvery(t *testing.T) {
	path := writeFile(t, t.TempDir(), "[servers.a]\naddr = \"127.0.0.1:1\"\nfollow_every = \"10m\"\n")
	got, err := Load(path, "/home/op")
	if err != nil || len(got) != 1 || got[0].FollowEvery != 10*time.Minute {
		t.Fatalf("Load = %+v, %v; want follow_every of 10 minutes", got, err)
	}
	for _, bad := range []string{"soon", "0s", "-5m"} {
		path := writeFile(t, t.TempDir(), "[servers.a]\naddr = \"127.0.0.1:1\"\nfollow_every = \""+bad+"\"\n")
		if _, err := Load(path, "/home/op"); err == nil || !strings.Contains(err.Error(), "follow_every") {
			t.Errorf("follow_every = %q: %v; want it refused", bad, err)
		}
	}
}
