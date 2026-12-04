//go:build windows

package platform

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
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

// startfForceOffFeedback (STARTF_FORCEOFFFEEDBACK): không cho Windows đổi con trỏ chuột sang "mũi tên + vòng xoay" trong lúc
// tiến trình con khởi động. Mặc định Windows bật con trỏ này ~2 giây mỗi khi một chương trình có giao diện được chạy.
const startfForceOffFeedback = 0x00000080

// DeskProc là một tiến trình con do StartOnDesktop tạo ra.
type DeskProc struct {
	Pid    int
	Stderr io.ReadCloser
	h      windows.Handle
	mu     sync.Mutex
	closed bool
	once   sync.Once
	done   chan struct{}
	err    error
}

// StartOnDesktop chạy exe (không cửa sổ, ưu tiên cao) trên desktop có tên cho trước của winsta0 (vd "Default", "Winlogon").
// Dùng ở chế độ dịch vụ để đặt FFmpeg lên đúng desktop đang hiển thị: chỉ tiến trình gắn với desktop đó mới chụp được hình
// của nó. Trước đây TailDesk tự gọi lại chính mình ("-ondesk") để làm việc này; vì taildesk.exe là chương trình có giao
// diện nên mỗi lần như vậy Windows hiện con trỏ "đang mở ứng dụng" (vòng xoay) khoảng 2 giây – tức là mỗi lần bộ mã hoá
// khởi động lại (đổi bitrate theo mạng, đổi màn hình…). Hàm này chạy thẳng FFmpeg và tắt hẳn con trỏ phản hồi đó.
func StartOnDesktop(desk, exe string, args []string) (*DeskProc, error) {
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), InheritHandle: 1}
	// Giữ khoá của os/exec trong lúc có handle "cho thừa hưởng" để tiến trình con khác không nhận nhầm.
	syscall.ForkLock.Lock()
	defer syscall.ForkLock.Unlock()
	var r, w windows.Handle
	if err := windows.CreatePipe(&r, &w, &sa, 0); err != nil {
		return nil, fmt.Errorf("CreatePipe: %w", err)
	}
	windows.SetHandleInformation(r, windows.HANDLE_FLAG_INHERIT, 0) // đầu đọc chỉ dành cho TailDesk
	nulName, _ := windows.UTF16PtrFromString("NUL")
	nul, err := windows.CreateFile(nulName, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, &sa, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		windows.CloseHandle(r)
		windows.CloseHandle(w)
		return nil, fmt.Errorf("mở NUL: %w", err)
	}
	si := windows.StartupInfo{Flags: windows.STARTF_USESTDHANDLES | startfForceOffFeedback, StdInput: nul, StdOutput: nul, StdErr: w}
	si.Cb = uint32(unsafe.Sizeof(si))
	if desk != "" {
		si.Desktop, _ = windows.UTF16PtrFromString(`winsta0\` + desk)
	}
	var pi windows.ProcessInformation
	exeP, _ := windows.UTF16PtrFromString(exe)
	err = windows.CreateProcess(exeP, cmdLine(exe, args), nil, nil, true, windows.CREATE_NO_WINDOW|windows.HIGH_PRIORITY_CLASS, nil, nil, &si, &pi)
	windows.CloseHandle(w)
	windows.CloseHandle(nul)
	if err != nil {
		windows.CloseHandle(r)
		return nil, fmt.Errorf("CreateProcess: %w", err)
	}
	windows.CloseHandle(pi.Thread)
	return &DeskProc{Pid: int(pi.ProcessId), Stderr: os.NewFile(uintptr(r), "ffmpeg-stderr"), h: pi.Process, done: make(chan struct{})}, nil
}

// Wait chờ tiến trình kết thúc; trả lỗi nếu mã thoát khác 0.
func (p *DeskProc) Wait() error {
	p.once.Do(func() {
		windows.WaitForSingleObject(p.h, windows.INFINITE)
		var code uint32
		windows.GetExitCodeProcess(p.h, &code)
		if code != 0 {
			p.err = fmt.Errorf("exit status %d", code)
		}
		p.mu.Lock()
		p.closed = true
		windows.CloseHandle(p.h)
		p.mu.Unlock()
		close(p.done)
	})
	<-p.done
	return p.err
}

func (p *DeskProc) Kill() {
	p.mu.Lock()
	if !p.closed {
		windows.TerminateProcess(p.h, 1)
	}
	p.mu.Unlock()
}

// Exited: tiến trình đã kết thúc (và Wait đã ghi nhận).
func (p *DeskProc) Exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}
