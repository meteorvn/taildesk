//go:build windows

package platform

import (
	"os/exec"
	"sync"
	"syscall"
	"unsafe"
)

var (
	procCreateJobObjectW         = kernel32.NewProc("CreateJobObjectW")
	procSetInformationJobObject  = kernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJobObject = kernel32.NewProc("AssignProcessToJobObject")
	procOpenProcess              = kernel32.NewProc("OpenProcess")
	procCloseHandle              = kernel32.NewProc("CloseHandle")

	jobOnce sync.Once
	job     uintptr
)

// ConfigureCmd ẩn cửa sổ console và đặt ưu tiên cao cho tiến trình con (FFmpeg).
func ConfigureCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000 | 0x00000080, // CREATE_NO_WINDOW | HIGH_PRIORITY_CLASS
	}
}

// AttachKillJob gắn tiến trình con vào một Job: khi TailDesk thoát, FFmpeg cũng tự đóng.
func AttachKillJob(pid int) {
	jobOnce.Do(func() {
		h, _, _ := procCreateJobObjectW.Call(0, 0)
		if h == 0 {
			return
		}
		var info [144]byte
		*(*uint32)(unsafe.Pointer(&info[16])) = 0x2000 // JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
		procSetInformationJobObject.Call(h, 9, uintptr(unsafe.Pointer(&info[0])), uintptr(len(info)))
		job = h
	})
	if job == 0 {
		return
	}
	ph, _, _ := procOpenProcess.Call(0x0100|0x0001, 0, uintptr(pid))
	if ph == 0 {
		return
	}
	procAssignProcessToJobObject.Call(job, ph)
	procCloseHandle.Call(ph)
}
