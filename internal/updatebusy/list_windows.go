//go:build windows

package updatebusy

import (
	"time"

	"github.com/shirou/gopsutil/v3/process"
)

// liveProcReader lists processes without process.Processes or process.NewProcess.
// gopsutil v3.24.5 implements both with NewProcessWithContext, which always
// calls CreateTimeWithContext. A Process struct literal reads the name, exe,
// and command line without that call. CreateTime is read only from creation,
// which the detector calls after the exe matches.
func liveProcReader() procReader {
	return procReader{
		Pids: process.Pids,
		Name: func(pid int32) (string, error) {
			return (&process.Process{Pid: pid}).Name()
		},
		Exe: func(pid int32) (string, error) {
			return (&process.Process{Pid: pid}).Exe()
		},
		Cmdline: func(pid int32) (string, error) {
			return (&process.Process{Pid: pid}).Cmdline()
		},
		CreateTime: func(pid int32) (int64, error) {
			return (&process.Process{Pid: pid}).CreateTime()
		},
	}
}

// DefaultList returns running processes with name, exe path, and command line.
func DefaultList() ([]Proc, error) {
	return liveProcReader().list()
}

// ProcessCreateTime reads one process creation time.
// Callers use it only after the exe path matches the desktop exe.
func ProcessCreateTime(pid int32) (time.Time, bool) {
	return liveProcReader().creation(pid)
}

// NewDetector returns a detector wired to the live process list.
func NewDetector() *Detector {
	return &Detector{List: DefaultList, CreateTime: ProcessCreateTime}
}
