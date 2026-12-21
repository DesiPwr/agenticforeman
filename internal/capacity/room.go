package capacity

import "context"

// Room is what a machine has free now, as placement weighs it:
// its free memory and Docker's room in MiB, its CPU idle in percent
// (Unknown when it cannot be read) and its plan usage, 0 to 1. A figure
// that cannot be read is 0, which counts for nothing.
type Room struct {
	FreeMemoryMB int
	DockerRoomMB int
	CPUIdle      float64
	Usage        float64
}

// Room reads the machine as its checks do, for placement to weigh the
// conductor by the same figures a worker reports.
func (g *Gate) Room(ctx context.Context) Room {
	r := Room{CPUIdle: Unknown}
	if g.Usage != nil {
		r.Usage, _ = g.Usage.PlanUsage()
	}
	if g.Machine != nil {
		if m, err := g.Machine.Read(ctx); err == nil {
			r.FreeMemoryMB, r.CPUIdle = int(max(m.FreeMemory, 0)>>20), m.CPUIdle
		}
	}
	if g.Docker != nil {
		if d, err := g.Docker.ReadDocker(ctx); err == nil {
			r.DockerRoomMB = int(max(d.Total-d.Used, 0) >> 20)
		}
	}
	return r
}
