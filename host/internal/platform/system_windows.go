//go:build windows

package platform

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Chế độ dịch vụ: TailDesk chạy bằng tài khoản hệ thống (LocalSystem) ngay trong phiên của người dùng.
// Nhờ vậy nó thấy và điều khiển được cả màn hình khoá, hộp thoại xin quyền (UAC) và cửa sổ chạy quyền quản trị –
// những thứ Windows đặt trên một "desktop bảo mật" (Winlogon) mà chương trình thường không được phép chạm tới.

var (
	procOpenInputDesktop          = user32.NewProc("OpenInputDesktop")
	procCloseDesktop              = user32.NewProc("CloseDesktop")
	procSetThreadDesktop          = user32.NewProc("SetThreadDesktop")
	procGetUserObjectInformationW = user32.NewProc("GetUserObjectInformationW")
	procWaitForSingleObject       = kernel32.NewProc("WaitForSingleObject")
	procGetExitCodeProcess        = kernel32.NewProc("GetExitCodeProcess")
)

var isSystem = func() bool {
	var tok windows.Token
	if windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &tok) != nil {
		return false
	}
	defer tok.Close()
	u, err := tok.GetTokenUser()
	return err == nil && u.User.Sid.IsWellKnown(windows.WinLocalSystemSid)
}()

// IsSystem: tiến trình này đang chạy bằng tài khoản hệ thống (do dịch vụ TailDesk khởi động).
func IsSystem() bool { return isSystem }

var deskFollow atomic.Bool

// EnableDesktopFollow bật việc bám theo desktop đang hiển thị (chỉ có tác dụng khi chạy quyền hệ thống).
func EnableDesktopFollow() bool {
	if isSystem {
		deskFollow.Store(true)
		startInputThread()
	}
	return isSystem
}

// DesktopFollowing: có đang bám theo desktop đang hiển thị không.
func DesktopFollowing() bool { return deskFollow.Load() }

func desktopName(h uintptr) string {
	var buf [128]uint16
	var need uint32
	r, _, _ := procGetUserObjectInformationW.Call(h, 2 /*UOI_NAME*/, uintptr(unsafe.Pointer(&buf[0])), unsafe.Sizeof(buf), uintptr(unsafe.Pointer(&need)))
	if r == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:])
}

// InputDesktop trả về tên desktop đang nhận bàn phím/chuột: "Default" là màn hình làm việc bình thường,
// "Winlogon" là màn hình khoá hoặc hộp thoại xin quyền. ok = false khi Windows không cho mở (chương trình
// quyền thường gặp desktop bảo mật).
func InputDesktop() (name string, ok bool) {
	h, _, _ := procOpenInputDesktop.Call(0, 0, 0x02000000 /*MAXIMUM_ALLOWED*/)
	if h == 0 {
		return "", false
	}
	defer procCloseDesktop.Call(h)
	return desktopName(h), true
}

// DeskFollower gắn luồng hệ điều hành hiện tại vào desktop đang hiển thị. Chỉ dùng trên goroutine đã gọi
// runtime.LockOSThread, và luồng đó không được tạo cửa sổ.
type DeskFollower struct {
	h    uintptr
	name string
	last time.Time
}

// Follow gắn lại nếu desktop đã đổi (tự giới hạn ~10 lần/giây). Trả về tên desktop đang gắn.
func (f *DeskFollower) Follow() string {
	if !deskFollow.Load() || time.Since(f.last) < 100*time.Millisecond {
		return f.name
	}
	f.last = time.Now()
	h, _, _ := procOpenInputDesktop.Call(0, 0, 0x02000000)
	if h == 0 {
		return f.name
	}
	name := desktopName(h)
	if name == f.name && f.h != 0 {
		procCloseDesktop.Call(h)
		return f.name
	}
	if r, _, _ := procSetThreadDesktop.Call(h); r == 0 {
		procCloseDesktop.Call(h)
		return f.name
	}
	if f.h != 0 {
		procCloseDesktop.Call(f.h)
	}
	f.h, f.name = h, name
	return name
}

// ---- Luồng riêng để gửi phím/chuột: SendInput chỉ tới được desktop mà luồng gọi đang gắn vào. ----

var inputCh chan func()

func startInputThread() {
	if inputCh != nil {
		return
	}
	inputCh = make(chan func(), 512)
	go func() {
		runtime.LockOSThread()
		var f DeskFollower
		for fn := range inputCh {
			f.Follow()
			fn()
		}
	}()
}

// onInputDesktop chạy fn trên luồng đang gắn với desktop hiển thị (chế độ dịch vụ), hoặc chạy ngay (chế độ thường).
func onInputDesktop(fn func()) {
	if !deskFollow.Load() || inputCh == nil {
		fn()
		return
	}
	done := make(chan struct{})
	inputCh <- func() { fn(); close(done) }
	<-done
}

// ---- Khởi động tiến trình ----

func cmdLine(exe string, args []string) *uint16 {
	parts := []string{syscall.EscapeArg(exe)}
	for _, a := range args {
		parts = append(parts, syscall.EscapeArg(a))
	}
	p, _ := syscall.UTF16PtrFromString(strings.Join(parts, " "))
	return p
}

func activeUserToken() (windows.Token, uint32, error) {
	sess := windows.WTSGetActiveConsoleSessionId()
	if sess == 0xFFFFFFFF {
		return 0, sess, errors.New("chưa có phiên màn hình nào")
	}
	var tok windows.Token
	if err := windows.WTSQueryUserToken(sess, &tok); err != nil {
		return 0, sess, fmt.Errorf("chưa có người dùng đăng nhập ở phiên %d: %w", sess, err)
	}
	return tok, sess, nil
}

// ActiveSession trả về số phiên màn hình đang dùng và có người dùng đã đăng nhập hay chưa.
func ActiveSession() (uint32, bool) {
	tok, sess, err := activeUserToken()
	if err != nil {
		return sess, false
	}
	tok.Close()
	return sess, true
}

// StartSystemInUserSession (dịch vụ gọi): chạy exe bằng quyền hệ thống NHƯNG trong phiên màn hình của người dùng
// đang đăng nhập, với biến môi trường của người dùng đó (để dùng đúng thư mục cấu hình %APPDATA% của họ).
func StartSystemInUserSession(exe string, args []string) (windows.Handle, uint32, error) {
	userTok, sess, err := activeUserToken()
	if err != nil {
		return 0, 0, err
	}
	defer userTok.Close()
	var self windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY|windows.TOKEN_ASSIGN_PRIMARY|windows.TOKEN_ADJUST_SESSIONID|windows.TOKEN_ADJUST_DEFAULT, &self); err != nil {
		return 0, 0, fmt.Errorf("OpenProcessToken: %w", err)
	}
	defer self.Close()
	var dup windows.Token
	if err := windows.DuplicateTokenEx(self, windows.MAXIMUM_ALLOWED, nil, windows.SecurityImpersonation, windows.TokenPrimary, &dup); err != nil {
		return 0, 0, fmt.Errorf("DuplicateTokenEx: %w", err)
	}
	defer dup.Close()
	if err := windows.SetTokenInformation(dup, windows.TokenSessionId, (*byte)(unsafe.Pointer(&sess)), 4); err != nil {
		return 0, 0, fmt.Errorf("SetTokenInformation(phiên %d): %w", sess, err)
	}
	pi, err := createAs(dup, userTok, exe, args)
	if err != nil {
		return 0, 0, err
	}
	windows.CloseHandle(pi.Thread)
	return pi.Process, sess, nil
}

func createAs(tok, envTok windows.Token, exe string, args []string) (*windows.ProcessInformation, error) {
	var env *uint16
	flags := uint32(windows.CREATE_UNICODE_ENVIRONMENT | windows.CREATE_NEW_PROCESS_GROUP)
	if err := windows.CreateEnvironmentBlock(&env, envTok, false); err != nil {
		env, flags = nil, windows.CREATE_NEW_PROCESS_GROUP
	} else {
		defer windows.DestroyEnvironmentBlock(env)
	}
	desk, _ := windows.UTF16PtrFromString(`winsta0\default`)
	si := windows.StartupInfo{Desktop: desk}
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	exeP, _ := windows.UTF16PtrFromString(exe)
	if err := windows.CreateProcessAsUser(tok, exeP, cmdLine(exe, args), nil, nil, false, flags, env, nil, &si, &pi); err != nil {
		return nil, fmt.Errorf("CreateProcessAsUser: %w", err)
	}
	return &pi, nil
}

// RunAsSessionUser (tiến trình quyền hệ thống gọi): chạy exe bằng quyền của người dùng đang đăng nhập –
// dùng để mở cửa sổ, trình duyệt… mà không cho chúng quyền hệ thống.
func RunAsSessionUser(exe string, args ...string) error {
	tok, _, err := activeUserToken()
	if err != nil {
		return err
	}
	defer tok.Close()
	pi, err := createAs(tok, tok, exe, args)
	if err != nil {
		return err
	}
	windows.CloseHandle(pi.Thread)
	windows.CloseHandle(pi.Process)
	return nil
}

// RunOnDesktop chạy exe trên desktop có tên cho trước (vd "Winlogon"), chờ nó kết thúc rồi thoát với cùng mã lỗi.
// TailDesk tự gọi lại chính mình với "-ondesk" để đặt FFmpeg lên đúng desktop đang hiển thị: chỉ tiến trình gắn với
// desktop đó mới chụp được hình của nó.
func RunOnDesktop(desk, exe string, args []string) {
	d, _ := windows.UTF16PtrFromString(`winsta0\` + desk)
	si := windows.StartupInfo{Desktop: d, Flags: windows.STARTF_USESTDHANDLES,
		StdInput: windows.Handle(syscall.Stdin), StdOutput: windows.Handle(syscall.Stdout), StdErr: windows.Handle(syscall.Stderr)}
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	exeP, _ := windows.UTF16PtrFromString(exe)
	if err := windows.CreateProcess(exeP, cmdLine(exe, args), nil, nil, true, windows.CREATE_NO_WINDOW|windows.HIGH_PRIORITY_CLASS, nil, nil, &si, &pi); err != nil {
		fmt.Fprintf(os.Stderr, "không chạy được %s trên desktop %s: %v\n", exe, desk, err)
		os.Exit(1)
	}
	windows.CloseHandle(pi.Thread)
	AttachKillJob(int(pi.ProcessId)) // tiến trình này bị tắt → FFmpeg tắt theo
	BoostChild(int(pi.ProcessId))
	procWaitForSingleObject.Call(uintptr(pi.Process), 0xFFFFFFFF)
	var code uint32 = 1
	procGetExitCodeProcess.Call(uintptr(pi.Process), uintptr(unsafe.Pointer(&code)))
	os.Exit(int(code))
}

// IntegrityNote mô tả mức quyền TailDesk đang chạy (ghi nhật ký và báo cho thiết bị).
func IntegrityNote() string {
	switch {
	case isSystem:
		return "system"
	case Elevated():
		return "admin"
	}
	return "user"
}
