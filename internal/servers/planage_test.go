package servers

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// plan_age is how long a server's plans wait for approval, kept by Save.
func TestLoadPlanAge(t *testing.T) {
	path := writeFile(t, t.TempDir(), "[servers.a]\naddr = \"127.0.0.1:1\"\nplan_age = \"72h\"\n")
	got, err := Load(path, "/home/op")
	if err != nil || len(got) != 1 || got[0].PlanAge != 72*time.Hour {
		t.Fatalf("Load = %+v, %v; want plan_age of 72 hours", got, err)
	}
	for _, bad := range []string{"later", "0s", "-1h"} {
		path := writeFile(t, t.TempDir(), "[servers.a]\naddr = \"127.0.0.1:1\"\nplan_age = \""+bad+"\"\n")
		if _, err := Load(path, "/home/op"); err == nil || !strings.Contains(err.Error(), "plan_age") {
			t.Errorf("plan_age = %q: %v; want it refused", bad, err)
		}
	}
	path = filepath.Join(t.TempDir(), "servers.toml")
	s := Server{Name: "a", Addr: "127.0.0.1:1", TokenFile: DefaultTokenFile("/home/op"), PlanAge: 240 * time.Hour}
	if err := Save(path, "/home/op", s); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(path, "/home/op"); err != nil || len(got) != 1 || !reflect.DeepEqual(got[0], s) {
		t.Errorf("Load after Save = %+v, %v; want [%+v]", got, err, s)
	}
}
