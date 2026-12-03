//go:build windows

// Package platform chứa toàn bộ phần gọi Windows API (chỉ dùng thư viện chuẩn).
package platform

import (
	"syscall"
	"unsafe"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	ole32    = syscall.NewLazyDLL("ole32.dll")
	dxgiDLL  = syscall.NewLazyDLL("dxgi.dll")

	procSendInput                     = user32.NewProc("SendInput")
	procGetSystemMetrics              = user32.NewProc("GetSystemMetrics")
	procGetCursorInfo                 = user32.NewProc("GetCursorInfo")
	procGetCursorPos                  = user32.NewProc("GetCursorPos")
	procLoadCursorW                   = user32.NewProc("LoadCursorW")
	procGetIconInfo                   = user32.NewProc("GetIconInfo")
	procGetDC                         = user32.NewProc("GetDC")
	procReleaseDC                     = user32.NewProc("ReleaseDC")
	procSetProcessDpiAwarenessContext = user32.NewProc("SetProcessDpiAwarenessContext")
	procCreateSyntheticPointerDevice  = user32.NewProc("CreateSyntheticPointerDevice")
	procInjectSyntheticPointerInput   = user32.NewProc("InjectSyntheticPointerInput")
	procDestroySyntheticPointerDevice = user32.NewProc("DestroySyntheticPointerDevice")
	procOpenClipboard                 = user32.NewProc("OpenClipboard")
	procCloseClipboard                = user32.NewProc("CloseClipboard")
	procEmptyClipboard                = user32.NewProc("EmptyClipboard")
	procGetClipboardData              = user32.NewProc("GetClipboardData")
	procSetClipboardData              = user32.NewProc("SetClipboardData")
	procMapVirtualKeyW                = user32.NewProc("MapVirtualKeyW")
	procGetObjectW                    = gdi32.NewProc("GetObjectW")
	procGetDIBits                     = gdi32.NewProc("GetDIBits")
	procDeleteObject                  = gdi32.NewProc("DeleteObject")
	procGlobalAlloc                   = kernel32.NewProc("GlobalAlloc")
	procGlobalLock                    = kernel32.NewProc("GlobalLock")
	procGlobalUnlock                  = kernel32.NewProc("GlobalUnlock")
	procCreateMutexW                  = kernel32.NewProc("CreateMutexW")
	procOpenMutexW                    = kernel32.NewProc("OpenMutexW")
	procCoInitializeEx                = ole32.NewProc("CoInitializeEx")
	procCoCreateInstance              = ole32.NewProc("CoCreateInstance")
	procCoTaskMemFree                 = ole32.NewProc("CoTaskMemFree")
	procCreateDXGIFactory1            = dxgiDLL.NewProc("CreateDXGIFactory1")
)

type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

type point struct{ X, Y int32 }
type rect struct{ Left, Top, Right, Bottom int32 }

// comCall gọi phương thức thứ idx trong vtable của một đối tượng COM.
func comCall(obj uintptr, idx int, args ...uintptr) uintptr {
	vtbl := *(*uintptr)(unsafe.Pointer(obj))
	fn := *(*uintptr)(unsafe.Pointer(vtbl + uintptr(idx)*unsafe.Sizeof(uintptr(0))))
	all := make([]uintptr, 0, len(args)+1)
	all = append(all, obj)
	all = append(all, args...)
	r, _, _ := syscall.SyscallN(fn, all...)
	return r
}

func comRelease(obj uintptr) {
	if obj != 0 {
		comCall(obj, 2)
	}
}

// EnableDPIAwareness để toạ độ chuột/màn hình là pixel thật trên mọi màn hình.
func EnableDPIAwareness() {
	if procSetProcessDpiAwarenessContext.Find() == nil {
		procSetProcessDpiAwarenessContext.Call(^uintptr(3)) // PER_MONITOR_AWARE_V2 (-4)
	}
}

// SingleInstance trả về false nếu đã có một bản TailDesk khác đang chạy.
var instMutex uintptr

// ReleaseInstance trả lại dấu "đang chạy" (trước khi nhường chỗ cho bản khác).
func ReleaseInstance() {
	if instMutex != 0 {
		procCloseHandle.Call(instMutex)
		instMutex = 0
	}
}

func SingleInstance(name string) bool {
	p, _ := syscall.UTF16PtrFromString(name)
	h, _, err := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(p)))
	if h == 0 {
		// Không tạo/mở được vì một TailDesk quyền cao hơn (dịch vụ) đang giữ → coi như đã có bản đang chạy.
		if errno, ok := err.(syscall.Errno); ok && errno == 5 {
			return false
		}
		return true
	}
	instMutex = h
	if errno, ok := err.(syscall.Errno); ok && errno == 183 { // ERROR_ALREADY_EXISTS
		procCloseHandle.Call(h)
		instMutex = 0
		return false
	}
	return true
}

// OtherInstance: đã có một TailDesk khác đang chạy (kể cả bản chạy quyền hệ thống mà tiến trình này không mở được).
func OtherInstance(name string) bool {
	p, _ := syscall.UTF16PtrFromString(name)
	h, _, err := procOpenMutexW.Call(0x00100000 /*SYNCHRONIZE*/, 0, uintptr(unsafe.Pointer(p)))
	if h != 0 {
		procCloseHandle.Call(h)
		return true
	}
	errno, _ := err.(syscall.Errno)
	return errno == 5 // ERROR_ACCESS_DENIED: có nhưng không được phép mở
}
