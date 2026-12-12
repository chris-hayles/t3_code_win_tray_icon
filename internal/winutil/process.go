//go:build windows

package winutil

import (
	"io"
	"os"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	createNoWindow   = 0x08000000
	createSuspended  = 0x00000004
	createUnicodeEnv = 0x00000400
)

// StartHiddenCmdWithJob runs cmd suspended, assigns it to job, and resumes the
// primary thread. envBlock nil inherits the parent environment. A non-nil
// block is the UTF-16 block from EnvironmentBlock.
func StartHiddenCmdWithJob(cmdArgs, workDir string, envBlock []uint16, job *Job, stdout, stderr *os.File) (pid int, proc windows.Handle, err error) {
	var outH, errH windows.Handle
	if stdout != nil {
		outH = windows.Handle(stdout.Fd())
	}
	if stderr != nil {
		errH = windows.Handle(stderr.Fd())
	}
	pi, err := startHiddenProcess(cmdArgs, workDir, envBlock, outH, errH, createSuspended)
	if err != nil {
		return 0, 0, err
	}
	if job != nil {
		if err := job.AssignProcess(pi.Process); err != nil {
			windows.TerminateProcess(pi.Process, 1)
			windows.CloseHandle(pi.Process)
			windows.CloseHandle(pi.Thread)
			return 0, 0, err
		}
	}
	k32 := windows.NewLazySystemDLL("kernel32.dll")
	resumeThread := k32.NewProc("ResumeThread")
	ret, _, e := resumeThread.Call(uintptr(pi.Thread))
	if ret == ^uintptr(0) {
		windows.TerminateProcess(pi.Process, 1)
		windows.CloseHandle(pi.Process)
		windows.CloseHandle(pi.Thread)
		return 0, 0, e
	}
	windows.CloseHandle(pi.Thread)
	return int(pi.ProcessId), pi.Process, nil
}

// startHiddenProcess runs cmd.exe hidden. envBlock nil inherits the parent
// environment. stdin is an inheritable \\.\NUL. A zero stdout or stderr uses
// that same NUL handle. A caller that captures output must clear
// HANDLE_FLAG_INHERIT on the pipe's read end before calling. extraFlags are
// OR'd with CREATE_NO_WINDOW and CREATE_UNICODE_ENVIRONMENT.
func startHiddenProcess(cmdArgs, workDir string, envBlock []uint16, stdout, stderr windows.Handle, extraFlags uint32) (windows.ProcessInformation, error) {
	cmdLine := `"` + comspec() + `" ` + cmdArgs
	cmdLine16, err := windows.UTF16PtrFromString(cmdLine)
	if err != nil {
		return windows.ProcessInformation{}, err
	}
	var wd16 *uint16
	if workDir != "" {
		wd16, err = windows.UTF16PtrFromString(workDir)
		if err != nil {
			return windows.ProcessInformation{}, err
		}
	}
	nul, err := openInheritableNUL()
	if err != nil {
		return windows.ProcessInformation{}, err
	}
	defer windows.CloseHandle(nul)
	if stdout != 0 {
		if err := makeInheritable(stdout); err != nil {
			return windows.ProcessInformation{}, err
		}
	} else {
		stdout = nul
	}
	if stderr != 0 {
		if err := makeInheritable(stderr); err != nil {
			return windows.ProcessInformation{}, err
		}
	} else {
		stderr = nul
	}
	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Flags = windows.STARTF_USESHOWWINDOW | windows.STARTF_USESTDHANDLES
	si.ShowWindow = windows.SW_HIDE
	si.StdInput = nul
	si.StdOutput = stdout
	si.StdErr = stderr
	var env *uint16
	if len(envBlock) > 0 {
		env = &envBlock[0]
	}
	var pi windows.ProcessInformation
	flags := uint32(createNoWindow|createUnicodeEnv) | extraFlags
	err = windows.CreateProcess(nil, cmdLine16, nil, nil, true, flags, env, wd16, &si, &pi)
	runtime.KeepAlive(envBlock)
	if err != nil {
		return windows.ProcessInformation{}, err
	}
	return pi, nil
}

func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	const stillActive = 259
	return code == stillActive
}

func IsPIDInJob(pid int, job *Job) bool {
	if job == nil || job.handle == 0 || pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var result int32
	if err := isProcessInJob(h, job.handle, &result); err != nil {
		return false
	}
	return result != 0
}

func isProcessInJob(process, job windows.Handle, result *int32) error {
	k32 := windows.NewLazySystemDLL("kernel32.dll")
	proc := k32.NewProc("IsProcessInJob")
	r, _, e := proc.Call(uintptr(process), uintptr(job), uintptr(unsafe.Pointer(result)))
	if r == 0 {
		return e
	}
	return nil
}

// RunHiddenCapture runs hidden cmd.exe with args (the `/d /c ...` portion) and captures stdout+stderr.
// envBlock nil inherits the parent environment.
func RunHiddenCapture(cmdArgs, workDir string, envBlock []uint16) ([]byte, int, error) {
	var sa windows.SecurityAttributes
	sa.Length = uint32(unsafe.Sizeof(sa))
	sa.InheritHandle = 1
	var rd, wr windows.Handle
	if err := windows.CreatePipe(&rd, &wr, &sa, 0); err != nil {
		return nil, -1, err
	}
	// Only the write end should be inherited. The child holding the read end deadlocks the capture.
	if err := windows.SetHandleInformation(rd, windows.HANDLE_FLAG_INHERIT, 0); err != nil {
		windows.CloseHandle(rd)
		windows.CloseHandle(wr)
		return nil, -1, err
	}
	readFile := os.NewFile(uintptr(rd), "r")
	pi, err := startHiddenProcess(cmdArgs, workDir, envBlock, wr, wr, 0)
	windows.CloseHandle(wr)
	if err != nil {
		readFile.Close()
		return nil, -1, err
	}
	windows.CloseHandle(pi.Thread)
	out, _ := io.ReadAll(readFile)
	readFile.Close()
	windows.WaitForSingleObject(pi.Process, windows.INFINITE)
	var code uint32
	windows.GetExitCodeProcess(pi.Process, &code)
	windows.CloseHandle(pi.Process)
	return out, int(code), nil
}

func ExeBaseMatches(cmdLine, exeName string) bool {
	return strings.Contains(strings.ToLower(cmdLine), strings.ToLower(exeName))
}

func comspec() string {
	if p := os.Getenv("COMSPEC"); p != "" {
		return p
	}
	return `C:\Windows\System32\cmd.exe`
}

func makeInheritable(h windows.Handle) error {
	if h == 0 {
		return nil
	}
	return windows.SetHandleInformation(h, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT)
}

func openInheritableNUL() (windows.Handle, error) {
	p, err := windows.UTF16PtrFromString(`\\.\NUL`)
	if err != nil {
		return 0, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return 0, err
	}
	if err := makeInheritable(h); err != nil {
		windows.CloseHandle(h)
		return 0, err
	}
	return h, nil
}
