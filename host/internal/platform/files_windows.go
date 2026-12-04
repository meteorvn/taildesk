//go:build windows

package platform

import (
	"errors"
	"runtime"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Phần nền cho truyền file: clipboard dạng file (giống Ctrl+C trong File Explorer), xác định cửa sổ dưới chỗ thả,
// và mở file bằng quyền của người đang đăng nhập khi TailDesk chạy quyền hệ thống.

var (
	advapi32                       = windows.NewLazySystemDLL("advapi32.dll")
	procImpersonateLoggedOnUser    = advapi32.NewProc("ImpersonateLoggedOnUser")
	procRevertToSelf               = advapi32.NewProc("RevertToSelf")
	procGetClipboardSequenceNumber = user32.NewProc("GetClipboardSequenceNumber")
	procRegisterClipboardFormatW   = user32.NewProc("RegisterClipboardFormatW")
	procIsClipboardFormatAvailable = user32.NewProc("IsClipboardFormatAvailable")
	procWindowFromPoint            = user32.NewProc("WindowFromPoint")
	procGetAncestor                = user32.NewProc("GetAncestor")
	procGetClassNameW              = user32.NewProc("GetClassNameW")
	procGetCursorPosF              = user32.NewProc("GetCursorPos")
	procSetForegroundWindowF       = user32.NewProc("SetForegroundWindow")
	procDragQueryFileW             = windows.NewLazySystemDLL("shell32.dll").NewProc("DragQueryFileW")
	procGetLogicalDrives           = kernel32.NewProc("GetLogicalDrives")
	cfPreferredDropEffect          uintptr
)

const cfHDROP = 15

func preferredDropEffect() uintptr {
	if cfPreferredDropEffect == 0 {
		p, _ := syscall.UTF16PtrFromString("Preferred DropEffect")
		cfPreferredDropEffect, _, _ = procRegisterClipboardFormatW.Call(uintptr(unsafe.Pointer(p)))
	}
	return cfPreferredDropEffect
}

// FileAccess cho biết lúc này có được truyền file không. Không cho khi máy đang ở màn hình khoá, hộp thoại xin quyền
// (UAC), hoặc chưa có ai đăng nhập: lúc đó TailDesk (quyền hệ thống) sẽ đọc/ghi được mọi file mà chưa ai xác nhận danh tính.
func FileAccess() (bool, string) {
	if name, ok := InputDesktop(); ok && !strings.EqualFold(name, "Default") {
		return false, "Máy tính đang ở màn hình khoá hoặc hộp thoại xin quyền – mở khoá rồi thử lại"
	} else if !ok && isSystem {
		return false, "Máy tính đang ở màn hình khoá – mở khoá rồi thử lại"
	}
	if isSystem {
		if _, has := ConsoleSession(); !has {
			return false, "Chưa có ai đăng nhập vào máy tính"
		}
	}
	return true, ""
}

// AsUser chạy fn bằng quyền của người đang đăng nhập (khi TailDesk chạy quyền hệ thống), để file được tạo ra thuộc về
// người đó và không đọc được file mà chính họ không có quyền đọc. Chế độ thường: chạy fn luôn.
func AsUser(fn func() error) error {
	if !isSystem {
		return fn()
	}
	tok, _, err := activeUserToken()
	if err != nil {
		return err
	}
	defer tok.Close()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if r, _, e := procImpersonateLoggedOnUser.Call(uintptr(tok)); r == 0 {
		return e
	}
	defer procRevertToSelf.Call()
	return fn()
}

// Folder là một thư mục gốc hiện trong hộp thoại truyền file.
type Folder struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// UserFolders: các thư mục quen thuộc của người đang đăng nhập và các ổ đĩa.
func UserFolders() []Folder {
	var tok windows.Token
	if isSystem {
		if t, _, err := activeUserToken(); err == nil {
			tok = t
			defer t.Close()
		}
	}
	var out []Folder
	for _, f := range []struct {
		name string
		id   *windows.KNOWNFOLDERID
	}{
		{"Màn hình nền", windows.FOLDERID_Desktop},
		{"Tải xuống", windows.FOLDERID_Downloads},
		{"Tài liệu", windows.FOLDERID_Documents},
		{"Ảnh", windows.FOLDERID_Pictures},
		{"Video", windows.FOLDERID_Videos},
		{"Nhạc", windows.FOLDERID_Music},
		{"Thư mục cá nhân", windows.FOLDERID_Profile},
	} {
		if p, err := tok.KnownFolderPath(f.id, 0); err == nil && p != "" {
			out = append(out, Folder{f.name, p})
		}
	}
	mask, _, _ := procGetLogicalDrives.Call()
	for i := 0; i < 26; i++ {
		if mask&(1<<uint(i)) == 0 {
			continue
		}
		root := string(rune('A'+i)) + `:\`
		p, _ := windows.UTF16PtrFromString(root)
		switch windows.GetDriveType(p) {
		case windows.DRIVE_FIXED, windows.DRIVE_REMOVABLE, windows.DRIVE_REMOTE:
			out = append(out, Folder{"Ổ " + root[:2], root})
		}
	}
	return out
}

// DesktopFolder: thư mục Màn hình nền của người đang đăng nhập.
func DesktopFolder() string {
	for _, f := range UserFolders() {
		if f.Name == "Màn hình nền" {
			return f.Path
		}
	}
	return ""
}

// ClipboardSeq tăng mỗi khi nội dung clipboard thay đổi.
func ClipboardSeq() uint32 {
	r, _, _ := procGetClipboardSequenceNumber.Call()
	return uint32(r)
}

// SetClipboardFiles đặt danh sách file vào clipboard như khi bấm Ctrl+C trong File Explorer (kiểu "chép", không phải "cắt").
func SetClipboardFiles(paths []string) error {
	if len(paths) == 0 {
		return errors.New("không có file")
	}
	var u []uint16
	for _, p := range paths {
		u = append(u, utf16.Encode([]rune(p))...)
		u = append(u, 0)
	}
	u = append(u, 0)
	const hdr = 20 // DROPFILES: pFiles, pt.x, pt.y, fNC, fWide
	size := hdr + len(u)*2
	if r, _, _ := procOpenClipboard.Call(0); r == 0 {
		return errors.New("clipboard đang bận")
	}
	defer procCloseClipboard.Call()
	procEmptyClipboard.Call()
	h, _, _ := procGlobalAlloc.Call(0x0042 /*GMEM_MOVEABLE|GMEM_ZEROINIT*/, uintptr(size))
	if h == 0 {
		return errors.New("hết bộ nhớ")
	}
	p, _, _ := procGlobalLock.Call(h)
	b := unsafe.Slice((*byte)(unsafe.Pointer(p)), size)
	*(*uint32)(unsafe.Pointer(&b[0])) = hdr
	*(*uint32)(unsafe.Pointer(&b[16])) = 1 // fWide
	copy(unsafe.Slice((*uint16)(unsafe.Pointer(&b[hdr])), len(u)), u)
	procGlobalUnlock.Call(h)
	if r, _, _ := procSetClipboardData.Call(cfHDROP, h); r == 0 {
		return errors.New("không đặt được clipboard")
	}
	if f := preferredDropEffect(); f != 0 {
		h2, _, _ := procGlobalAlloc.Call(0x0042, 4)
		if h2 != 0 {
			p2, _, _ := procGlobalLock.Call(h2)
			*(*uint32)(unsafe.Pointer(p2)) = 1 // DROPEFFECT_COPY
			procGlobalUnlock.Call(h2)
			procSetClipboardData.Call(f, h2)
		}
	}
	return nil
}

// ClipboardFiles đọc danh sách file đang nằm trong clipboard (sau khi người dùng bấm Ctrl+C trên file/thư mục).
func ClipboardFiles() []string {
	if r, _, _ := procIsClipboardFormatAvailable.Call(cfHDROP); r == 0 {
		return nil
	}
	if r, _, _ := procOpenClipboard.Call(0); r == 0 {
		return nil
	}
	defer procCloseClipboard.Call()
	h, _, _ := procGetClipboardData.Call(cfHDROP)
	if h == 0 {
		return nil
	}
	n, _, _ := procDragQueryFileW.Call(h, 0xFFFFFFFF, 0, 0)
	var out []string
	for i := uintptr(0); i < n && i < 1000; i++ {
		l, _, _ := procDragQueryFileW.Call(h, i, 0, 0)
		buf := make([]uint16, l+1)
		procDragQueryFileW.Call(h, i, uintptr(unsafe.Pointer(&buf[0])), l+1)
		out = append(out, windows.UTF16ToString(buf))
	}
	return out
}

// DropTarget xem dưới vị trí con trỏ chuột là gì: "desktop" (màn hình nền), "explorer" (cửa sổ thư mục) hay "app".
// Trả về cả cửa sổ gốc để đưa nó lên trước khi dán.
func DropTarget() (kind string, hwnd uintptr) {
	var pt struct{ X, Y int32 }
	procGetCursorPosF.Call(uintptr(unsafe.Pointer(&pt)))
	w, _, _ := procWindowFromPoint.Call(uintptr(*(*int64)(unsafe.Pointer(&pt))))
	if w == 0 {
		return "desktop", 0
	}
	root, _, _ := procGetAncestor.Call(w, 2 /*GA_ROOT*/)
	if root == 0 {
		root = w
	}
	var buf [64]uint16
	procGetClassNameW.Call(root, uintptr(unsafe.Pointer(&buf[0])), 64)
	switch windows.UTF16ToString(buf[:]) {
	case "Progman", "WorkerW":
		return "desktop", root
	case "CabinetWClass", "ExploreWClass":
		return "explorer", root
	}
	return "app", root
}

// FocusWindow đưa cửa sổ lên trước để nhận lệnh dán.
func FocusWindow(hwnd uintptr) {
	if hwnd != 0 {
		onInputDesktop(func() { procSetForegroundWindowF.Call(hwnd) })
	}
}

// IsHidden: file/thư mục bị ẩn hoặc là file hệ thống (không hiện trong hộp thoại).
func IsHidden(path string) bool {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	a, err := windows.GetFileAttributes(p)
	return err == nil && a&(windows.FILE_ATTRIBUTE_HIDDEN|windows.FILE_ATTRIBUTE_SYSTEM) != 0
}
