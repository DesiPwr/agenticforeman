package app

import (
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/cli"
)

func TestNamedFillsPlanAge(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeServers(t, home, "[servers.team]\naddr = \"127.0.0.1:7766\"\nplan_age = \"72h\"\n")
	o, _, err := named(cli.ServeOptions{Server: "team"}, home)
	if err != nil || o.PlanAge != 72*time.Hour {
		t.Fatalf("named = %+v, %v; want the server's plan_age", o, err)
	}
	o, _, err = named(cli.ServeOptions{Server: "team", PlanAge: time.Hour}, home)
	if err != nil || o.PlanAge != time.Hour {
		t.Fatalf("named with --plan-age = %+v, %v; want the flag's", o, err)
	}
}
