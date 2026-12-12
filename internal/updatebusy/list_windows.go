//go:build windows

package updatebusy

import (
	"strings"
	"time"

	"github.com/shirou/gopsutil/v3/process"
)

// DefaultList returns running processes with name, exe path, and command line.
func DefaultList() ([]Proc, error) {
	procs, err := process.Processes()
	if err != nil {
		return nil, err
	}
	out := make([]Proc, 0, len(procs))
	for _, p := range procs {
		item := Proc{PID: p.Pid}
		if name, err := p.Name(); err == nil {
			item.Name = name
		}
		if exe, err := p.Exe(); err == nil {
			item.ExePath = exe
		}
		if cmd, err := p.Cmdline(); err == nil {
			item.CmdLine = cmd
		}
		if item.Name == "" && item.ExePath == "" && item.CmdLine == "" {
			continue
		}
		// Skip our own capture noise reduction: empty names already dropped.
		if strings.TrimSpace(item.Name) == "" && strings.TrimSpace(item.ExePath) == "" {
			continue
		}
		out = append(out, item)
	}
	return out, nil
}

// ProcessCreateTime reads one process creation time.
// Callers use it only after the exe path matches the desktop exe.
func ProcessCreateTime(pid int32) (time.Time, bool) {
	if pid <= 0 {
		return time.Time{}, false
	}
	p, err := process.NewProcess(pid)
	if err != nil {
		return time.Time{}, false
	}
	ms, err := p.CreateTime()
	if err != nil || ms <= 0 {
		return time.Time{}, false
	}
	return time.UnixMilli(ms), true
}

// NewDetector returns a detector wired to the live process list.
func NewDetector() *Detector {
	return &Detector{List: DefaultList, CreateTime: ProcessCreateTime}
}
