package stockengine

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

// A job with kill-on-close covers daemon termination, including children
// that have no console available for a graceful control event.
var (
	kernel32        = syscall.NewLazyDLL("kernel32.dll")
	createJob       = kernel32.NewProc("CreateJobObjectW")
	configureJob    = kernel32.NewProc("SetInformationJobObject")
	assignJob       = kernel32.NewProc("AssignProcessToJobObject")
	generateControl = kernel32.NewProc("GenerateConsoleCtrlEvent")
)

const (
	processNewGroup   = 0x00000200
	jobExtendedLimits = 9
	jobKillOnClose    = 0x00002000
	processSetQuota   = 0x0100
	processTerminate  = 0x0001
	controlBreak      = 1
)

type jobBasicLimits struct {
	ProcessUserTime int64
	JobUserTime     int64
	Flags           uint32
	MinWorkingSet   uintptr
	MaxWorkingSet   uintptr
	MaxProcesses    uint32
	Affinity        uintptr
	Priority        uint32
	Scheduling      uint32
}

type jobLimits struct {
	Basic      jobBasicLimits
	IO         [6]uint64
	Memory     uintptr
	JobMemory  uintptr
	PeakMemory uintptr
	PeakJob    uintptr
}

func configureChild(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: processNewGroup, HideWindow: true}
}

func attachChild(p *os.Process) (func() error, error) {
	handle, _, err := createJob.Call(0, 0)
	if handle == 0 {
		return nil, err
	}
	closeJob := func() error { return syscall.CloseHandle(syscall.Handle(handle)) }
	settings := jobLimits{}
	settings.Basic.Flags = jobKillOnClose
	ok, _, err := configureJob.Call(handle, jobExtendedLimits, uintptr(unsafe.Pointer(&settings)), unsafe.Sizeof(settings))
	if ok == 0 {
		return nil, errors.Join(err, closeJob())
	}
	process, err := syscall.OpenProcess(processSetQuota|processTerminate, false, uint32(p.Pid))
	if err != nil {
		return nil, errors.Join(err, closeJob())
	}
	ok, _, assignErr := assignJob.Call(handle, uintptr(process))
	closeErr := syscall.CloseHandle(process)
	if ok == 0 {
		return nil, errors.Join(assignErr, closeErr, closeJob())
	}
	if closeErr != nil {
		return nil, errors.Join(closeErr, closeJob())
	}
	return closeJob, nil
}

func gracefulStop(p *os.Process) error {
	ok, _, err := generateControl.Call(controlBreak, uintptr(p.Pid))
	if ok == 0 {
		return err
	}
	return nil
}

func forceStop(p *os.Process) error { return p.Kill() }
