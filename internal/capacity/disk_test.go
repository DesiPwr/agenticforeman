package capacity

import (
	"context"
	"errors"
	"testing"
)

type fakeDisk string

func (f fakeDisk) Low(context.Context) string { return string(f) }

func TestGateWaitsOnLowDisk(t *testing.T) {
	unsupported := fakeMachine{err: errors.ErrUnsupported}
	tests := []struct {
		name  string
		disk  DiskReader
		usage fakeUsage
		check string
		why   string
	}{
		{name: "room on both disks", disk: fakeDisk("")},
		{name: "a low disk waits with why", disk: fakeDisk("low disk: 12 GB free on the host, under 20 GB"),
			check: CheckDisk, why: "low disk: 12 GB free on the host, under 20 GB"},
		{name: "the weekly cap still stops first", disk: fakeDisk("low disk: 1.0 GB free in Docker, under 20 GB"),
			usage: fakeUsage{weekly: 0.99}, check: CheckWeekly},
		{name: "no disk reader is not checked"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := &Gate{Limits: limits(), Machine: unsupported, Disk: tt.disk, Usage: tt.usage}
			v := g.Check(context.Background(), 0, 0)
			if v.Check != tt.check || (tt.why != "" && v.Reason != tt.why) {
				t.Errorf("Check = %+v, want check %q saying %q", v, tt.check, tt.why)
			}
		})
	}
}
