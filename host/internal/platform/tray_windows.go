//go:build windows

package platform

import (
	"os"
	"os/exec"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

var (
	procRegisterClassExW    = user32.NewProc("RegisterClassExW")
	procCreateWindowExW     = user32.NewProc("CreateWindowExW")
	procDefWindowProcW      = user32.NewProc("DefWindowProcW")
	procGetMessageW         = user32.NewProc("GetMessageW")
	procTranslateMessage    = user32.NewProc("TranslateMessage")
	procDispatchMessageW    = user32.NewProc("DispatchMessageW")
	procPostMessageW        = user32.NewProc("PostMessageW")
	procPostQuitMessage     = user32.NewProc("PostQuitMessage")
	procCreatePopupMenu     = user32.NewProc("CreatePopupMenu")
	procAppendMenuW         = user32.NewProc("AppendMenuW")
	procTrackPopupMenu      = user32.NewProc("TrackPopupMenu")
	procDestroyMenu         = user32.NewProc("DestroyMenu")
	procSetForegroundWindow = user32.NewProc("SetForegroundWindow")
	procLoadImageW          = user32.NewProc("LoadImageW")
	procLoadIconW           = user32.NewProc("LoadIconW")
	procRegisterWindowMsgW  = user32.NewProc("RegisterWindowMessageW")
	procMessageBoxW         = user32.NewProc("MessageBoxW")
	procShellNotifyIconW    = shell32.NewProc("Shell_NotifyIconW")
	procGetModuleHandleW    = kernel32.NewProc("GetModuleHandleW")
)

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type msg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
	_       uint32
}

type notifyIconData struct {
	CbSize           uint32
	HWnd             uintptr
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            uintptr
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UVersion         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         guid
	HBalloonIcon     uintptr
}

const (
	wmApp          = 0x8000
	wmTray         = wmApp + 1
	wmTrayUpdate   = wmApp + 2
	wmQuitTray     = wmApp + 3
	wmCommand      = 0x0111
	wmLButtonUp    = 0x0202
	wmLButtonDbl   = 0x0203
	wmRButtonUp    = 0x0205
	nimAdd         = 0
	nimModify      = 1
	nimDelete      = 2
	nifMessage     = 0x1
	nifIcon        = 0x2
	nifTip         = 0x4
	nifInfo        = 0x10
	mfString       = 0x0
	mfGrayed       = 0x1
	mfSeparator    = 0x800
	tpmReturnCmd   = 0x0100
	tpmRightButton = 0x0002
)

// TrayItem là một dòng trong menu chuột phải của biểu tượng khay hệ thống.
type TrayItem struct {
	Label    func() string // nhãn động (ví dụ mã ghép nối hiện tại)
	Disabled bool
	OnClick  func()
}

// Tray hiển thị biểu tượng TailDesk ở góc phải thanh Taskbar.
type Tray struct {
	IconPath string
	Tooltip  string
	Items    []TrayItem // Label == nil nghĩa là đường kẻ phân cách
	OnOpen   func()     // nhấp đúp / nhấp trái

	mu        sync.Mutex
	hwnd      uintptr
	nid       notifyIconData
	taskbarRe uint32
	pendingT  string
	pendingM  string
}

func utf16Copy(dst []uint16, s string) {
	u, _ := syscall.UTF16FromString(s)
	if len(u) > len(dst) {
		u = u[:len(dst)]
		u[len(u)-1] = 0
	}
	copy(dst, u)
}

// Run tạo biểu tượng và chạy vòng lặp thông điệp (chặn cho đến khi Quit).
func (t *Tray) Run() error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	inst, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString("TailDeskTray")
	wc := wndClassEx{
		WndProc:   syscall.NewCallback(t.wndProc),
		Instance:  inst,
		ClassName: className,
	}
	wc.Size = uint32(unsafe.Sizeof(wc))
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	hwnd, _, err := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(className)), 0, 0, 0, 0, 0, 0, 0, inst, 0)
	if hwnd == 0 {
		return err
	}
	t.mu.Lock()
	t.hwnd = hwnd
	t.mu.Unlock()
	tb, _ := syscall.UTF16PtrFromString("TaskbarCreated")
	r, _, _ := procRegisterWindowMsgW.Call(uintptr(unsafe.Pointer(tb)))
	t.taskbarRe = uint32(r)
	t.addIcon()

	var m msg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&t.nid)))
	return nil
}

func (t *Tray) loadIcon() uintptr {
	if t.IconPath != "" {
		p, _ := syscall.UTF16PtrFromString(t.IconPath)
		h, _, _ := procLoadImageW.Call(0, uintptr(unsafe.Pointer(p)), 1 /*IMAGE_ICON*/, 0, 0, 0x10|0x40 /*LOADFROMFILE|DEFAULTSIZE*/)
		if h != 0 {
			return h
		}
	}
	h, _, _ := procLoadIconW.Call(0, 32512) // IDI_APPLICATION
	return h
}

func (t *Tray) addIcon() {
	t.nid = notifyIconData{HWnd: t.hwnd, UID: 1, UFlags: nifMessage | nifIcon | nifTip, UCallbackMessage: wmTray, HIcon: t.loadIcon()}
	t.nid.CbSize = uint32(unsafe.Sizeof(t.nid))
	utf16Copy(t.nid.SzTip[:], t.Tooltip)
	procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&t.nid)))
}

// Notify hiện thông báo nhỏ cạnh khay hệ thống (an toàn khi gọi từ goroutine khác).
func (t *Tray) Notify(title, text string) {
	t.mu.Lock()
	t.pendingT, t.pendingM = title, text
	h := t.hwnd
	t.mu.Unlock()
	if h != 0 {
		procPostMessageW.Call(h, wmTrayUpdate, 0, 0)
	}
}

// SetTooltip đổi dòng chữ hiện khi rê chuột lên biểu tượng.
func (t *Tray) SetTooltip(s string) {
	t.mu.Lock()
	t.Tooltip = s
	h := t.hwnd
	t.mu.Unlock()
	if h != 0 {
		procPostMessageW.Call(h, wmTrayUpdate, 1, 0)
	}
}

// Quit đóng biểu tượng và kết thúc Run.
func (t *Tray) Quit() {
	t.mu.Lock()
	h := t.hwnd
	t.mu.Unlock()
	if h != 0 {
		procPostMessageW.Call(h, wmQuitTray, 0, 0)
	}
}

func (t *Tray) wndProc(hwnd uintptr, message uint32, wparam, lparam uintptr) uintptr {
	switch message {
	case wmTray:
		switch uint32(lparam & 0xFFFF) {
		case wmLButtonDbl, wmLButtonUp:
			if t.OnOpen != nil {
				go t.OnOpen()
			}
		case wmRButtonUp:
			t.showMenu()
		}
		return 0
	case wmTrayUpdate:
		t.mu.Lock()
		if wparam == 1 {
			t.nid.UFlags = nifTip
			utf16Copy(t.nid.SzTip[:], t.Tooltip)
		} else {
			t.nid.UFlags = nifInfo
			utf16Copy(t.nid.SzInfoTitle[:], t.pendingT)
			utf16Copy(t.nid.SzInfo[:], t.pendingM)
			t.nid.DwInfoFlags = 1 // NIIF_INFO
		}
		t.mu.Unlock()
		procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&t.nid)))
		return 0
	case wmQuitTray:
		procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&t.nid)))
		procPostQuitMessage.Call(0)
		return 0
	}
	if t.taskbarRe != 0 && message == t.taskbarRe { // Explorer khởi động lại
		t.addIcon()
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wparam, lparam)
	return r
}

func (t *Tray) showMenu() {
	menu, _, _ := procCreatePopupMenu.Call()
	defer procDestroyMenu.Call(menu)
	for i, it := range t.Items {
		if it.Label == nil {
			procAppendMenuW.Call(menu, mfSeparator, 0, 0)
			continue
		}
		flags := uintptr(mfString)
		if it.Disabled {
			flags |= mfGrayed
		}
		s, _ := syscall.UTF16PtrFromString(it.Label())
		procAppendMenuW.Call(menu, flags, uintptr(i+1), uintptr(unsafe.Pointer(s)))
	}
	var p point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	procSetForegroundWindow.Call(t.hwnd)
	cmd, _, _ := procTrackPopupMenu.Call(menu, tpmReturnCmd|tpmRightButton, uintptr(p.X), uintptr(p.Y), 0, t.hwnd, 0)
	if cmd > 0 && int(cmd) <= len(t.Items) {
		if f := t.Items[cmd-1].OnClick; f != nil {
			go f()
		}
	}
}

// MessageBox hiện hộp thoại thông báo đơn giản.
func MessageBox(title, text string) {
	t, _ := syscall.UTF16PtrFromString(title)
	m, _ := syscall.UTF16PtrFromString(text)
	procMessageBoxW.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), 0x40)
}

func findBrowser() string {
	pf, pf86, local := os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LOCALAPPDATA")
	for _, p := range []string{
		pf86 + `\Microsoft\Edge\Application\msedge.exe`,
		pf + `\Microsoft\Edge\Application\msedge.exe`,
		pf + `\Google\Chrome\Application\chrome.exe`,
		pf86 + `\Google\Chrome\Application\chrome.exe`,
		local + `\Google\Chrome\Application\chrome.exe`,
	} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func startBrowser(exe, args string) bool {
	cmd := exec.Command(exe)
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `"` + exe + `" ` + args}
	return cmd.Start() == nil
}

// OpenAppWindow mở bảng điều khiển dưới dạng cửa sổ ứng dụng (Edge --app), không có thanh địa chỉ.
// Nếu TailDesk đang chạy quyền Admin và không có lối tắt để mở bằng quyền thường (xem ShellOpen),
// trang được mở bằng trình duyệt mặc định qua Explorer.
func OpenAppWindow(url string) {
	if exe := findBrowser(); exe != "" && !Elevated() {
		if startBrowser(exe, `--app=`+url+` --window-size=1100,780 --no-first-run`) {
			return
		}
	}
	exec.Command("explorer.exe", url).Start()
}

// OpenClientWindow mở cửa sổ "Kết nối tới máy khác": một cửa sổ ứng dụng riêng, có hồ sơ riêng
// (không lẫn với trình duyệt hằng ngày) và được bật sẵn các tuỳ chọn cho điều khiển từ xa.
func OpenClientWindow(url, profileDir string) bool {
	exe := findBrowser()
	if exe == "" {
		exec.Command("explorer.exe", url).Start()
		return false
	}
	os.MkdirAll(profileDir, 0o700)
	args := `--app=` + url +
		` --user-data-dir="` + profileDir + `"` +
		` --window-size=1280,800 --no-first-run --no-default-browser-check` +
		` --autoplay-policy=no-user-gesture-required` + // âm thanh phát ngay, không cần bấm
		` --enable-features=WebRtcAllowH265Receive,PlatformHEVCDecoderSupport` // nhận H.265, giải mã bằng GPU
	return startBrowser(exe, args)
}

// ShellOpen nhờ Explorer mở một tệp/lối tắt. Chương trình được mở theo cách này chạy bằng quyền
// người dùng thường, kể cả khi TailDesk đang chạy quyền Admin.
func ShellOpen(path string) bool {
	return exec.Command("explorer.exe", path).Start() == nil
}

var procIsUserAnAdmin = shell32.NewProc("IsUserAnAdmin")

// Elevated cho biết tiến trình đang chạy với quyền Admin.
func Elevated() bool {
	r, _, _ := procIsUserAnAdmin.Call()
	return r != 0
}
