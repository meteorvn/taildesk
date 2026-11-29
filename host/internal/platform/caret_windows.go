//go:build windows

package platform

import "unsafe"

var (
	procGetForegroundWindow      = user32.NewProc("GetForegroundWindow")
	procGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")
	procGetGUIThreadInfo         = user32.NewProc("GetGUIThreadInfo")
	procClientToScreen           = user32.NewProc("ClientToScreen")
)

type guiThreadInfo struct {
	CbSize        uint32
	Flags         uint32
	HwndActive    uintptr
	HwndFocus     uintptr
	HwndCapture   uintptr
	HwndMenuOwner uintptr
	HwndMoveSize  uintptr
	HwndCaret     uintptr
	RcCaret       rect
}

// GetCaret cho biết cửa sổ đang dùng có con trỏ nhập chữ (đang ở ô nhập liệu) hay không, và vị trí của nó.
func GetCaret() Caret {
	fg, _, _ := procGetForegroundWindow.Call()
	if fg == 0 {
		return Caret{}
	}
	tid, _, _ := procGetWindowThreadProcessId.Call(fg, 0)
	gi := guiThreadInfo{}
	gi.CbSize = uint32(unsafe.Sizeof(gi))
	if r, _, _ := procGetGUIThreadInfo.Call(tid, uintptr(unsafe.Pointer(&gi))); r == 0 || gi.HwndCaret == 0 {
		return Caret{}
	}
	rc := gi.RcCaret
	if rc.Left == 0 && rc.Top == 0 && rc.Right == 0 && rc.Bottom == 0 {
		// Nhiều ứng dụng đặt con trỏ nhưng để khung trống: ClientToScreen sẽ ra góc trên-trái của cửa sổ (sai).
		return Caret{Active: true, NoRect: true}
	}
	p := point{gi.RcCaret.Left, gi.RcCaret.Top}
	procClientToScreen.Call(gi.HwndCaret, uintptr(unsafe.Pointer(&p)))
	h := int(gi.RcCaret.Bottom - gi.RcCaret.Top)
	if h <= 0 {
		h = 16
	}
	return Caret{Active: true, X: int(p.X), Y: int(p.Y), H: h}
}
