package capacity

import "context"

// CheckDisk is the check that the host disk and Docker's each have room for
// a new stack. A stack that fills Docker's disk makes Docker fail every
// other ticket's stack too.
const CheckDisk = "disk"

// DiskReader says why the disks have no room for a new stack, or "" when
// they have. *disk.Guard is one.
type DiskReader interface {
	Low(ctx context.Context) string
}

// checkDisk is the disks' verdict and whether they failed it, once the
// plan's usage, which can stop the run for good, has had its say.
func (g *Gate) checkDisk(ctx context.Context, l Limits, r Reading) (Verdict, bool) {
	if g.Disk == nil {
		return Verdict{}, false
	}
	why := g.Disk.Low(ctx)
	if why == "" {
		return Verdict{}, false
	}
	if v := l.Check(Reading{FreeMemory: Unknown, Load: Unknown, CPUIdle: Unknown, Usage: r.Usage, Weekly: r.Weekly}, 0, 0); !v.OK() {
		return v, true
	}
	return Verdict{Check: CheckDisk, Reason: why}, true
}
