//go:build windows

package winutil

import (
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// jobBasicAccounting matches JOBOBJECT_BASIC_ACCOUNTING_INFORMATION.
// x/sys v0.25.0 has the information class and no struct for it.
// Field order and alignment are locked by TestJobBasicAccountingLayout:
// Sizeof == 48 and Offsetof(ActiveProcesses) == 40.
type jobBasicAccounting struct {
	TotalUserTime             int64
	TotalKernelTime           int64
	ThisPeriodTotalUserTime   int64
	ThisPeriodTotalKernelTime int64
	TotalPageFaultCount       uint32
	TotalProcesses            uint32
	ActiveProcesses           uint32
	TotalTerminatedProcesses  uint32
}

type Job struct {
	handle windows.Handle
}

func NewKillOnCloseJob() (*Job, error) {
	h, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(
		h,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	)
	if err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	return &Job{handle: h}, nil
}

func (j *Job) AssignProcess(process windows.Handle) error {
	return windows.AssignProcessToJobObject(j.handle, process)
}

func (j *Job) Close() error {
	if j == nil || j.handle == 0 {
		return nil
	}
	h := j.handle
	j.handle = 0
	return windows.CloseHandle(h)
}

func (j *Job) Handle() windows.Handle {
	return j.handle
}

func (j *Job) OwnsPID(pid int) bool {
	return IsPIDInJob(pid, j)
}

// TerminateAndWait kills every process in the job and polls ActiveProcesses
// until the job is empty or timeout elapses. Closing the handle stays separate
// so callers can keep IsOwnedPID true for the drain.
func (j *Job) TerminateAndWait(timeout time.Duration) (bool, error) {
	if j == nil || j.handle == 0 {
		return true, nil
	}
	if err := windows.TerminateJobObject(j.handle, 1); err != nil {
		return false, err
	}
	deadline := time.Now().Add(timeout)
	for {
		n, err := j.activeProcesses()
		if err != nil {
			return false, err
		}
		if n == 0 {
			return true, nil
		}
		remain := time.Until(deadline)
		if remain <= 0 {
			return false, nil
		}
		if remain > 100*time.Millisecond {
			remain = 100 * time.Millisecond
		}
		time.Sleep(remain)
	}
}

func (j *Job) activeProcesses() (uint32, error) {
	var info jobBasicAccounting
	err := windows.QueryInformationJobObject(
		j.handle,
		windows.JobObjectBasicAccountingInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
		nil,
	)
	if err != nil {
		return 0, err
	}
	return info.ActiveProcesses, nil
}
