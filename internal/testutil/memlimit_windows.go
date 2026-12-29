//go:build windows

package testutil

import (
	"errors"
	"fmt"
	"syscall"
	"unsafe"
)

var (
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	procCreateJobObjectW         = kernel32.NewProc("CreateJobObjectW")
	procSetInformationJobObject  = kernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJobObject = kernel32.NewProc("AssignProcessToJobObject")
	procGetProcessMemoryInfo     = kernel32.NewProc("K32GetProcessMemoryInfo")
)

// jobExtendedLimit is JOBOBJECT_EXTENDED_LIMIT_INFORMATION (winnt.h).
type jobExtendedLimit struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
	IOCounters              [6]uint64
	ProcessMemoryLimit      uintptr
	JobMemoryLimit          uintptr
	PeakProcessMemoryUsed   uintptr
	PeakJobMemoryUsed       uintptr
}

const (
	jobObjectExtendedLimitInformation = 9
	jobObjectLimitProcessMemory       = 0x100
)

// LimitMemory caps the memory this process may commit at n bytes; past it,
// allocations fail. It puts the process in a job object of its own.
func LimitMemory(n uint64) error {
	job, _, err := procCreateJobObjectW.Call(0, 0)
	if job == 0 {
		return fmt.Errorf("CreateJobObjectW: %w", err)
	}
	info := jobExtendedLimit{LimitFlags: jobObjectLimitProcessMemory, ProcessMemoryLimit: uintptr(n)}
	if r, _, err := procSetInformationJobObject.Call(job, jobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info)); r == 0 {
		return fmt.Errorf("SetInformationJobObject: %w", err)
	}
	self, err := syscall.GetCurrentProcess()
	if err != nil {
		return err
	}
	if r, _, err := procAssignProcessToJobObject.Call(job, uintptr(self)); r == 0 {
		return fmt.Errorf("AssignProcessToJobObject: %w", err)
	}
	return nil
}

// RaiseMemoryLimit is implemented for Linux only: another job object
// would only narrow the limit LimitMemory set.
func RaiseMemoryLimit(uint64) error {
	return errors.ErrUnsupported
}

// processMemoryCounters is PROCESS_MEMORY_COUNTERS (psapi.h).
type processMemoryCounters struct {
	cb                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
}

// CommittedMemory is the memory this process has committed, the amount
// LimitMemory caps.
func CommittedMemory() (uint64, error) {
	now, _, err := CommittedMemoryPeak()
	return now, err
}

// CommittedMemoryPeak is the memory this process has committed
// (PagefileUsage, as CommittedMemory), and the most it has committed at any
// time since it started (PeakPagefileUsage), which never goes down.
func CommittedMemoryPeak() (now, peak uint64, err error) {
	self, err := syscall.GetCurrentProcess()
	if err != nil {
		return 0, 0, err
	}
	var m processMemoryCounters
	m.cb = uint32(unsafe.Sizeof(m))
	if r, _, err := procGetProcessMemoryInfo.Call(uintptr(self), uintptr(unsafe.Pointer(&m)), uintptr(m.cb)); r == 0 {
		return 0, 0, fmt.Errorf("GetProcessMemoryInfo: %w", err)
	}
	return uint64(m.PagefileUsage), uint64(m.PeakPagefileUsage), nil
}
