package workers

import (
	"context"
	"errors"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

func TestWorkersListsEveryMachineByName(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	none, err := f.svc.Workers(ctx)
	must(t, err)
	if none == nil || len(none) != 0 {
		t.Fatalf("with no machines Workers = %#v, want an empty list", none)
	}
	for _, name := range []string{"box", "ark"} {
		_, err := f.ask(t, f.link(t), name, fullOffer())
		must(t, err)
	}
	_, err = f.svc.ApproveWorker(ctx, "box", api.WorkerApprove{By: "ann"})
	must(t, err)
	ms, err := f.svc.Workers(ctx)
	must(t, err)
	got := map[string]string{}
	for _, m := range ms {
		got[m.Name] = m.State
	}
	if len(ms) != 2 || got["box"] != store.MachineApproved || got["ark"] != store.MachineAsked {
		t.Fatalf("Workers = %v", got)
	}
}

func TestAnUnknownMachineIsNotFound(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.Worker(ctx, "ghost"); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("Worker(ghost) = %v", err)
	}
	if _, err := f.svc.ApproveWorker(ctx, "ghost", api.WorkerApprove{By: "ann"}); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("ApproveWorker(ghost) = %v", err)
	}
	if _, err := f.svc.JoinAnswer(ctx, "no-such-request"); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("JoinAnswer(unknown) = %v", err)
	}
}

func TestTheLinkSettingAndTurningItOff(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.TurnOffJoinLink(ctx, "ann"); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("turning off with no link = %v, want ErrConflict", err)
	}
	for _, hours := range []int{0, 721} {
		if _, err := f.svc.SetJoinLinkHours(ctx, hours, "ann"); !errors.Is(err, api.ErrInvalid) {
			t.Fatalf("SetJoinLinkHours(%d) = %v, want ErrInvalid", hours, err)
		}
	}
	l, err := f.svc.SetJoinLinkHours(ctx, 2, "ann")
	if err != nil || l.Hours != 2 {
		t.Fatalf("SetJoinLinkHours(2) = %+v, %v", l, err)
	}
	f.link(t)
	l, err = f.svc.JoinLink(ctx)
	must(t, err)
	if l.State != api.LinkOn || l.ExpiresAt == nil || l.MadeAt == nil || l.ExpiresAt.Sub(*l.MadeAt).Hours() != 2 {
		t.Fatalf("a link made with the 2-hour setting = %+v", l)
	}
	l, err = f.svc.TurnOffJoinLink(ctx, "ann")
	if err != nil || l.State != api.LinkOff || l.Link != "" || l.OffBy != "ann" {
		t.Fatalf("TurnOffJoinLink = %+v, %v", l, err)
	}
}
