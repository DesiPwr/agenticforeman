package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestMachineServes(t *testing.T) {
	cases := []struct {
		servers []string
		want    bool
	}{
		{nil, false},
		{[]string{}, false},
		{[]string{"other"}, false},
		{[]string{"main"}, true},
		{[]string{"other", "main"}, true},
		{[]string{AllServers}, true},
	}
	for _, c := range cases {
		if got := (Machine{Servers: c.servers}).Serves("main"); got != c.want {
			t.Errorf("Machine{Servers: %v}.Serves(main) = %v, want %v", c.servers, got, c.want)
		}
	}
}

func TestJoinLinksOneLiveAtATime(t *testing.T) {
	s, _ := openTest(t)
	ctx := context.Background()
	if _, err := s.LatestJoinLink(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("LatestJoinLink on an empty store = %v, want ErrNotFound", err)
	}
	first, err := s.MakeJoinLink(ctx, "code-1", "ann", 24*time.Hour)
	if err != nil {
		t.Fatalf("MakeJoinLink: %v", err)
	}
	if first.ExpiresAt.Sub(first.MadeAt) != 24*time.Hour || first.MadeBy != "ann" {
		t.Fatalf("link %+v", first)
	}
	second, err := s.MakeJoinLink(ctx, "code-2", "bob", time.Hour)
	if err != nil {
		t.Fatalf("MakeJoinLink again: %v", err)
	}
	old, err := s.JoinLinkByCode(ctx, "code-1")
	if err != nil {
		t.Fatalf("JoinLinkByCode: %v", err)
	}
	if old.OffAt.IsZero() || old.OffBy != "bob" {
		t.Fatalf("making a new link left the old one on: %+v", old)
	}
	latest, err := s.LatestJoinLink(ctx)
	if err != nil || latest.ID != second.ID {
		t.Fatalf("LatestJoinLink = %+v, %v, want the second", latest, err)
	}
	if _, err := s.JoinLinkByCode(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("JoinLinkByCode(nope) = %v", err)
	}
}

func TestUseJoinLinkOnce(t *testing.T) {
	s, _ := openTest(t)
	ctx := context.Background()
	l, err := s.MakeJoinLink(ctx, "code", "ann", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UseJoinLink(ctx, l.ID, "box"); err != nil {
		t.Fatalf("UseJoinLink: %v", err)
	}
	if err := s.UseJoinLink(ctx, l.ID, "other"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UseJoinLink twice = %v, want ErrNotFound", err)
	}
	got, _ := s.JoinLinkByCode(ctx, "code")
	if got.UsedBy != "box" || got.UsedAt.IsZero() {
		t.Fatalf("used link %+v", got)
	}
	l2, _ := s.MakeJoinLink(ctx, "code2", "ann", time.Hour)
	if err := s.TurnOffJoinLink(ctx, "ann"); err != nil {
		t.Fatalf("TurnOffJoinLink: %v", err)
	}
	if err := s.UseJoinLink(ctx, l2.ID, "box"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("using a link turned off = %v, want ErrNotFound", err)
	}
	if err := s.TurnOffJoinLink(ctx, "ann"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("turning off with none on = %v, want ErrNotFound", err)
	}
}

func TestWorkerSettingsDefaultAndKeep(t *testing.T) {
	s, _ := openTest(t)
	ctx := context.Background()
	got, err := s.WorkerSettings(ctx)
	if err != nil || got.LinkHours != DefaultLinkHours {
		t.Fatalf("WorkerSettings = %+v, %v, want %d hours", got, err, DefaultLinkHours)
	}
	if err := s.SetWorkerSettings(ctx, WorkerSettings{LinkHours: 2}); err != nil {
		t.Fatalf("SetWorkerSettings: %v", err)
	}
	if got, _ := s.WorkerSettings(ctx); got.LinkHours != 2 {
		t.Fatalf("kept %+v", got)
	}
	if err := s.SetWorkerSettings(ctx, WorkerSettings{LinkHours: 0}); err == nil {
		t.Fatal("kept a link that lasts no time")
	}
}

func TestMachineJoinsKeepTheRequest(t *testing.T) {
	s, _ := openTest(t)
	ctx := context.Background()
	m, err := s.CreateMachine(ctx, Machine{Name: "box", Owner: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	j, err := s.AddMachineJoin(ctx, MachineJoin{MachineID: m.ID, RequestID: "r1", PublicKey: "pk", Request: `{"a":1}`, Facts: `{}`, Recommendation: `{}`})
	if err != nil {
		t.Fatalf("AddMachineJoin: %v", err)
	}
	if j.AskedAt.IsZero() {
		t.Fatal("no time asked")
	}
	if err := s.SetMachineJoinKey(ctx, m.ID, "sealed"); err != nil {
		t.Fatalf("SetMachineJoinKey: %v", err)
	}
	got, err := s.MachineJoinByRequest(ctx, "r1")
	if err != nil || got.SealedKey != "sealed" || got.Request != `{"a":1}` {
		t.Fatalf("MachineJoinByRequest = %+v, %v", got, err)
	}
	if got, err := s.MachineJoinOf(ctx, m.ID); err != nil || got.RequestID != "r1" {
		t.Fatalf("MachineJoinOf = %+v, %v", got, err)
	}
	if _, err := s.MachineJoinByRequest(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown request = %v", err)
	}
	if _, err := s.MachineJoinOf(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown machine = %v", err)
	}
	if err := s.SetMachineJoinKey(ctx, 999, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SetMachineJoinKey unknown = %v", err)
	}
}

func TestWorkerRefusalsAreKept(t *testing.T) {
	s, _ := openTest(t)
	ctx := context.Background()
	if _, err := s.AddWorkerRefusal(ctx, WorkerRefusal{Who: "box", What: "join", Detail: "link used"}); err != nil {
		t.Fatalf("AddWorkerRefusal: %v", err)
	}
	if _, err := s.AddWorkerRefusal(ctx, WorkerRefusal{What: "join"}); err == nil {
		t.Fatal("kept a refusal naming nobody")
	}
	got, err := s.ListWorkerRefusals(ctx)
	if err != nil || len(got) != 1 || got[0].Detail != "link used" || got[0].At.IsZero() {
		t.Fatalf("ListWorkerRefusals = %+v, %v", got, err)
	}
}
