//go:build windows

package multipass

import (
	"errors"
	"fmt"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32             = windows.NewLazySystemDLL("kernel32.dll")
	globalMemoryStatusEx = kernel32.NewProc("GlobalMemoryStatusEx")
	getSystemTimes       = kernel32.NewProc("GetSystemTimes")
	hostCPU              cpuSampler
)

// Windows reports cumulative CPU times. All dashboard clients share the
// previous sample so a burst of requests cannot shorten the sample window.
type cpuSampler struct {
	mu          sync.Mutex
	at          time.Time
	idle, total uint64
	percent     *float64
}

func (s *cpuSampler) read() (*float64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if now.Sub(s.at) < time.Second {
		return s.percent, nil
	}
	var idle, kernel, user windows.Filetime
	if ok, _, err := getSystemTimes.Call(uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&kernel)), uintptr(unsafe.Pointer(&user))); ok == 0 {
		return nil, fmt.Errorf("GetSystemTimes: %w", err)
	}
	ticks := func(t windows.Filetime) uint64 { return uint64(t.HighDateTime)<<32 | uint64(t.LowDateTime) }
	// Kernel time includes idle time.
	return s.sample(now, ticks(idle), ticks(kernel)+ticks(user)), nil
}

func (s *cpuSampler) sample(now time.Time, idle, total uint64) *float64 {
	s.percent = nil
	if !s.at.IsZero() && total > s.total && idle >= s.idle && idle-s.idle <= total-s.total {
		usage := 100 * (1 - float64(idle-s.idle)/float64(total-s.total))
		s.percent = &usage
	}
	s.at, s.idle, s.total = now, idle, total
	return s.percent
}

// Layout of Win32 MEMORYSTATUSEX. The final five fields contain page file
// and virtual address space counts, which the dashboard doesn't need.
type memoryStatusEx struct {
	length, load                     uint32
	totalPhysical, availablePhysical uint64
	_                                [5]uint64
}

// GetHostResources reads physical memory and the Windows system volume
// directly. Keep whichever measurements succeeded if one API fails.
func GetHostResources() (HostResources, error) {
	const mib = 1 << 20
	res := newHostResources()
	cpu, cpuErr := hostCPU.read()
	res.CPUUsagePercent = cpu
	var memErr error
	var mem memoryStatusEx
	mem.length = uint32(unsafe.Sizeof(mem))
	if ok, _, err := globalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&mem))); ok == 0 {
		memErr = fmt.Errorf("GlobalMemoryStatusEx: %w", err)
	} else {
		res.TotalMemoryMB = int64(mem.totalPhysical / mib)
		res.UsedMemoryMB = int64((mem.totalPhysical - mem.availablePhysical) / mib)
	}

	available, total, err := systemDiskSpace()
	if err != nil {
		return res, errors.Join(cpuErr, memErr, fmt.Errorf("system disk usage: %w", err))
	}
	res.TotalDiskMB = int64(total / mib)
	res.UsedDiskMB = int64((total - available) / mib)
	return res, errors.Join(cpuErr, memErr)
}

func systemDiskSpace() (available, total uint64, err error) {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return 0, 0, err
	}
	path, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, 0, err
	}
	// Both counts account for the current user's disk quota.
	err = windows.GetDiskFreeSpaceEx(path, &available, &total, nil)
	return available, total, err
}
