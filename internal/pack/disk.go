package pack

import (
	"cmp"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/disk"
)

// Disk is [disk]: the free space, in GB, the host disk and Docker's each
// need before a ticket's stack or a check starts, and the floor under which
// a running check is stopped. Zero keeps afm's default (20, 20 and 5).
type Disk struct {
	HostMinGB   int
	DockerMinGB int
	FloorGB     int
}

// Limits are the pack's thresholds as the disk guard takes them.
func (d Disk) Limits() disk.Limits {
	return disk.Limits{HostMin: int64(d.HostMinGB) * disk.GB, DockerMin: int64(d.DockerMinGB) * disk.GB,
		Floor: int64(d.FloorGB) * disk.GB}.WithDefaults()
}

var diskKeys = []string{"host_min_gb", "docker_min_gb", "floor_gb"}

// readDisk reads [disk]; no section, or a key left out, keeps afm's
// default. A floor at or over either threshold would stop checks as soon as
// they were let start, so it is refused.
func readDisk(t table) (Disk, error) {
	r := reader{t: t, section: "disk"}
	if err := r.only(diskKeys); err != nil {
		return Disk{}, err
	}
	n := func(key string) int {
		if _, ok := t[key]; !ok {
			return 0
		}
		return r.count(key)
	}
	d := Disk{HostMinGB: n("host_min_gb"), DockerMinGB: n("docker_min_gb"), FloorGB: n("floor_gb")}
	if r.err != nil {
		return Disk{}, r.err
	}
	l := d.Limits()
	if l.Floor >= min(l.HostMin, l.DockerMin) {
		return Disk{}, fmt.Errorf("[disk] floor_gb %d must be under host_min_gb and docker_min_gb (%d and %d)",
			l.Floor/disk.GB, cmp.Or(d.HostMinGB, int(disk.DefaultHostMin/disk.GB)), cmp.Or(d.DockerMinGB, int(disk.DefaultDockerMin/disk.GB)))
	}
	return d, nil
}
