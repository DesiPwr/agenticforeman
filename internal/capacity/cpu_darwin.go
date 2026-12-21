//go:build darwin && cgo

package capacity

/*
#include <mach/mach.h>

// cpu_ticks reads the host's CPU time counters, summed over every core. The
// counters are 32 bits wide and wrap; CPUMeter starts a new baseline then.
static kern_return_t cpu_ticks(unsigned long long *idle, unsigned long long *total) {
	host_cpu_load_info_data_t info;
	mach_msg_type_number_t count = HOST_CPU_LOAD_INFO_COUNT;
	mach_port_t host = mach_host_self();
	kern_return_t kr = host_statistics(host, HOST_CPU_LOAD_INFO, (host_info_t)&info, &count);
	mach_port_deallocate(mach_task_self(), host);
	if (kr != KERN_SUCCESS) {
		return kr;
	}
	*idle = info.cpu_ticks[CPU_STATE_IDLE];
	*total = (unsigned long long)info.cpu_ticks[CPU_STATE_USER] + info.cpu_ticks[CPU_STATE_SYSTEM] +
		info.cpu_ticks[CPU_STATE_IDLE] + info.cpu_ticks[CPU_STATE_NICE];
	return KERN_SUCCESS;
}
*/
import "C"

import (
	"context"
	"fmt"
)

func readCPUTicks(context.Context) (cpuTicks, error) {
	var idle, total C.ulonglong
	if kr := C.cpu_ticks(&idle, &total); kr != C.KERN_SUCCESS {
		return cpuTicks{}, fmt.Errorf("read CPU idle: host_statistics failed with %d", int(kr))
	}
	return cpuTicks{idle: uint64(idle), total: uint64(total)}, nil
}
