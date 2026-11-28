//go:build windows

package platform

import (
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

// Camera ảo DirectShow qua thư viện softcam.dll. Ứng dụng như Zoom, Meet trên Chrome, OBS, Discord
// thấy thiết bị "DirectShow Softcam".
var (
	softcam             = syscall.NewLazyDLL("softcam.dll")
	procScCreate        = softcam.NewProc("scCreateCamera")
	procScDelete        = softcam.NewProc("scDeleteCamera")
	procScSendFrame     = softcam.NewProc("scSendFrame")
	procScIsConnected   = softcam.NewProc("scIsConnected")
	advapi32Cam         = syscall.NewLazyDLL("advapi32.dll")
	procConvertSDDL     = advapi32Cam.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
	procSetKernelObjSec = advapi32Cam.NewProc("SetKernelObjectSecurity")
	procOpenFileMapping = kernel32.NewProc("OpenFileMappingW")
	procOpenMutex       = kernel32.NewProc("OpenMutexW")
	procLocalFreeCam    = kernel32.NewProc("LocalFree")
)

// Khoá đăng ký của bộ lọc DirectShow "DirectShow Softcam".
const softcamCLSIDKey = `CLSID\{AEF3B972-5FA5-4647-9571-358EB472BC9E}\InprocServer32`

// Tên hai đối tượng dùng chung giữa TailDesk (bên gửi hình) và ứng dụng mở camera (bên nhận).
var softcamObjects = []string{"DirectShow Softcam/SharedMemory", "DirectShow Softcam/NamedMutex"}

// VirtualCamera là camera ảo nhận ảnh BGR 24-bit.
type VirtualCamera struct {
	mu   sync.Mutex // softcam không cho gửi hình và xoá camera cùng lúc
	h    uintptr
	W, H int
	// Note ghi lại điều cần báo cho người dùng (ví dụ không mở được quyền cho ứng dụng thường).
	Note string
}

func softcamPath() string {
	exe, err := os.Executable()
	if err != nil {
		return "softcam.dll"
	}
	return filepath.Join(filepath.Dir(exe), "softcam.dll")
}

// softcamRegisteredPath trả về đường dẫn DLL mà Windows đang dùng cho camera ảo ("" = chưa đăng ký).
func softcamRegisteredPath() string {
	key, err := syscall.UTF16PtrFromString(softcamCLSIDKey)
	if err != nil {
		return ""
	}
	var h syscall.Handle
	if syscall.RegOpenKeyEx(syscall.HKEY_CLASSES_ROOT, key, 0, syscall.KEY_READ, &h) != nil {
		return ""
	}
	defer syscall.RegCloseKey(h)
	buf := make([]uint16, 1024)
	n := uint32(len(buf) * 2)
	var typ uint32
	if syscall.RegQueryValueEx(h, nil, nil, &typ, (*byte)(unsafe.Pointer(&buf[0])), &n) != nil {
		return ""
	}
	return syscall.UTF16ToString(buf)
}

// ensureSoftcamRegistered đăng ký camera ảo với Windows nếu bộ cài chưa làm (hoặc đăng ký đang trỏ tới
// bản cũ ở thư mục khác). Cần quyền quản trị – TailDesk bình thường chạy với quyền này.
// Dùng regsvr32 (tiến trình riêng) thay vì gọi thẳng DllRegisterServer: hàm đó cần một luồng COM "sạch",
// điều mà chương trình Go không bảo đảm được.
func ensureSoftcamRegistered() error {
	reg := softcamRegisteredPath()
	if strings.EqualFold(reg, softcamPath()) {
		return nil
	}
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	cmd := exec.Command(filepath.Join(root, "System32", "regsvr32.exe"), "/s", softcamPath())
	ConfigureCmd(cmd)
	err := cmd.Run()
	if err == nil && softcamRegisteredPath() != "" {
		return nil
	}
	if reg != "" {
		if _, e := os.Stat(reg); e == nil {
			return nil // đã có một bản đăng ký khác còn dùng được (cùng vùng nhớ chung) → vẫn chạy
		}
	}
	return fmt.Errorf("không đăng ký được camera ảo với Windows (%v) – hãy chạy lại bộ cài TailDesk và chọn mục “Camera ảo”", err)
}

// openToDesktopApps cho ứng dụng thường (không chạy quyền quản trị) mở được vùng nhớ chứa hình.
// TailDesk chạy quyền quản trị nên mặc định Windows chỉ cho ứng dụng cùng quyền quản trị ghi vào các
// đối tượng nó tạo ra; softcam phía ứng dụng lại cần quyền ghi → nếu không nới quyền thì Zoom, Chrome…
// thấy camera nhưng không bao giờ có hình.
func openToDesktopApps() error {
	// SYSTEM, Administrators và người đang đăng nhập tại máy: toàn quyền trên hai đối tượng này.
	dacl, err := sddlToSD("D:(A;;GA;;;SY)(A;;GA;;;BA)(A;;GA;;;IU)")
	if err != nil {
		return err
	}
	defer procLocalFreeCam.Call(dacl)
	// Nhãn mức tin cậy "trung bình": phòng khi Windows gắn mức "cao" cho đối tượng do tiến trình quản trị tạo.
	label, _ := sddlToSD("S:(ML;;NW;;;ME)")
	if label != 0 {
		defer procLocalFreeCam.Call(label)
	}
	const (
		writeDAC   = 0x00040000
		writeOwner = 0x00080000
		daclInfo   = 0x4
		labelInfo  = 0x10
	)
	var firstErr error
	for i, name := range softcamObjects {
		p, _ := syscall.UTF16PtrFromString(name)
		open := procOpenFileMapping
		if i == 1 {
			open = procOpenMutex
		}
		h, _, e := open.Call(writeDAC|writeOwner, 0, uintptr(unsafe.Pointer(p)))
		if h == 0 {
			h, _, e = open.Call(writeDAC, 0, uintptr(unsafe.Pointer(p)))
		}
		if h == 0 {
			if firstErr == nil {
				firstErr = fmt.Errorf("mở %s: %v", name, e)
			}
			continue
		}
		if r, _, e := procSetKernelObjSec.Call(h, daclInfo, dacl); r == 0 && firstErr == nil {
			firstErr = fmt.Errorf("đặt quyền %s: %v", name, e)
		}
		if label != 0 {
			procSetKernelObjSec.Call(h, labelInfo, label) // không bắt buộc, lỗi thì bỏ qua
		}
		syscall.CloseHandle(syscall.Handle(h))
	}
	return firstErr
}

func sddlToSD(sddl string) (uintptr, error) {
	p, _ := syscall.UTF16PtrFromString(sddl)
	var sd uintptr
	if r, _, e := procConvertSDDL.Call(uintptr(unsafe.Pointer(p)), 1, uintptr(unsafe.Pointer(&sd)), 0); r == 0 {
		return 0, fmt.Errorf("ConvertStringSecurityDescriptor: %v", e)
	}
	return sd, nil
}

// VirtualCameraInstalled cho biết bản cài có kèm camera ảo không.
func VirtualCameraInstalled() bool {
	_, err := os.Stat(softcamPath())
	return err == nil
}

// NewVirtualCamera tạo camera ảo kích thước w×h.
func NewVirtualCamera(w, h int, fps float32) (*VirtualCamera, error) {
	if !VirtualCameraInstalled() {
		return nil, fmt.Errorf("bản TailDesk trên máy tính thiếu camera ảo (softcam.dll) – hãy cài lại TailDesk bản mới nhất và chọn mục “Camera ảo”")
	}
	if err := softcam.Load(); err != nil {
		return nil, fmt.Errorf("không nạp được camera ảo (softcam.dll): %v", err)
	}
	if err := ensureSoftcamRegistered(); err != nil {
		return nil, err
	}
	// Tham số float đi qua thanh ghi XMM: Go nạp cả XMM0–3 bằng giá trị 4 tham số đầu nên truyền bit pattern là đủ.
	r, _, _ := procScCreate.Call(uintptr(w), uintptr(h), uintptr(math.Float32bits(fps)))
	if r == 0 {
		return nil, fmt.Errorf("không tạo được camera ảo (một chương trình khác đang phát hình vào “DirectShow Softcam”)")
	}
	c := &VirtualCamera{h: r, W: w, H: h}
	if err := openToDesktopApps(); err != nil {
		c.Note = "không mở được quyền cho ứng dụng thường (" + err.Error() + ")"
	}
	return c, nil
}

// Send gửi một khung hình BGR24 (từ trên xuống) kích thước W×H×3.
func (c *VirtualCamera) Send(bgr []byte) {
	if c == nil || len(bgr) < c.W*c.H*3 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.h != 0 {
		procScSendFrame.Call(c.h, uintptr(unsafe.Pointer(&bgr[0])))
	}
}

// InUse cho biết có ứng dụng nào trên máy tính đang mở camera ảo không.
func (c *VirtualCamera) InUse() bool {
	if c == nil || procScIsConnected.Find() != nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.h == 0 {
		return false
	}
	r, _, _ := procScIsConnected.Call(c.h)
	return r&0xff != 0
}

// Close xoá camera ảo.
func (c *VirtualCamera) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.h != 0 {
		procScDelete.Call(c.h)
		c.h = 0
	}
}
