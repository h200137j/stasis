package procutil

import (
	"github.com/shirou/gopsutil/v3/mem"
)

// SystemMemoryStat is total and currently-used physical memory, in bytes.
type SystemMemoryStat struct {
	Total uint64
	Used  uint64
}

// SystemMemory reads current system-wide memory usage. Used already
// excludes reclaimable page/buffer cache (gopsutil computes it the same
// way `free` does), so it reflects genuine memory pressure rather than
// cache that the kernel would happily evict on its own.
func SystemMemory() (SystemMemoryStat, error) {
	vm, err := mem.VirtualMemory()
	if err != nil {
		return SystemMemoryStat{}, err
	}
	return SystemMemoryStat{Total: vm.Total, Used: vm.Used}, nil
}
