//go:build windows

package winutil

import (
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestNewKillOnCloseJobSetsLimit(t *testing.T) {
	job, err := NewKillOnCloseJob()
	if err != nil {
		t.Fatal(err)
	}
	defer job.Close()

	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	err = windows.QueryInformationJobObject(
		job.Handle(),
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	if info.BasicLimitInformation.LimitFlags&windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE == 0 {
		t.Fatalf("kill-on-close not set, flags=%#x", info.BasicLimitInformation.LimitFlags)
	}
	if info.BasicLimitInformation.LimitFlags&windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK != 0 {
		t.Fatal("breakaway is allowed")
	}
}

func TestJobBasicAccountingLayout(t *testing.T) {
	var info jobBasicAccounting
	if unsafe.Sizeof(info) != 48 {
		t.Fatalf("Sizeof = %d, want 48", unsafe.Sizeof(info))
	}
	if unsafe.Offsetof(info.ActiveProcesses) != 40 {
		t.Fatalf("Offsetof(ActiveProcesses) = %d, want 40", unsafe.Offsetof(info.ActiveProcesses))
	}
}

func TestTerminateAndWait_DrainsPing(t *testing.T) {
	job, err := NewKillOnCloseJob()
	if err != nil {
		t.Fatal(err)
	}
	defer job.Close()

	_, proc, err := StartHiddenCmdWithJob(`/d /c ping -n 30 127.0.0.1`, t.TempDir(), nil, job, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(proc)

	deadline := time.Now().Add(5 * time.Second)
	var active uint32
	for {
		active, err = job.activeProcesses()
		if err != nil {
			t.Fatal(err)
		}
		if active >= 2 {
			break
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("ActiveProcesses = %d, want the cmd wrapper and ping", active)
		}
		time.Sleep(20 * time.Millisecond)
	}

	start := time.Now()
	drained, err := job.TerminateAndWait(5 * time.Second)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if !drained {
		t.Fatalf("not drained after %s", elapsed)
	}
	if elapsed >= 5*time.Second {
		t.Fatalf("drain took %s, want under 5s", elapsed)
	}
	left, err := job.activeProcesses()
	if err != nil {
		t.Fatal(err)
	}
	if left != 0 {
		t.Fatalf("ActiveProcesses = %d after drain, want 0", left)
	}
}
