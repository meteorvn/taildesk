//go:build windows

package platform

import (
	"fmt"
	"os/exec"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// Màn hình ảo qua Parsec Virtual Display Driver (cài riêng bằng bộ cài TailDesk).
// Giao thức điều khiển theo dự án mã nguồn mở nomi-san/parsec-vdd.
var (
	setupapi                         = syscall.NewLazyDLL("setupapi.dll")
	procSetupDiGetClassDevsW         = setupapi.NewProc("SetupDiGetClassDevsW")
	procSetupDiEnumDeviceInterfaces  = setupapi.NewProc("SetupDiEnumDeviceInterfaces")
	procSetupDiGetDeviceInterfaceDtl = setupapi.NewProc("SetupDiGetDeviceInterfaceDetailW")
	procSetupDiDestroyDeviceInfoList = setupapi.NewProc("SetupDiDestroyDeviceInfoList")
	procCreateEventW                 = kernel32.NewProc("CreateEventW")
	procGetOverlappedResult          = kernel32.NewProc("GetOverlappedResult")
	procChangeDisplaySettingsExW     = user32.NewProc("ChangeDisplaySettingsExW")

	vddAdapterGUID = guid{0x00b41627, 0x04c4, 0x429e, [8]byte{0xa2, 0x6e, 0x02, 0x65, 0xcf, 0x50, 0xc8, 0xfa}}
)

const (
	vddIoctlAdd    = 0x0022e004
	vddIoctlRemove = 0x0022a008
	vddIoctlUpdate = 0x0022a00c
)

func vddOpen() (syscall.Handle, error) {
	if setupapi.Load() != nil {
		return 0, fmt.Errorf("thiếu setupapi")
	}
	set, _, _ := procSetupDiGetClassDevsW.Call(uintptr(unsafe.Pointer(&vddAdapterGUID)), 0, 0, 0x02|0x10) // PRESENT | DEVICEINTERFACE
	if set == 0 || set == ^uintptr(0) {
		return 0, fmt.Errorf("chưa cài màn hình ảo")
	}
	defer procSetupDiDestroyDeviceInfoList.Call(set)
	type ifaceData struct {
		Size     uint32
		GUID     guid
		Flags    uint32
		Reserved uintptr
	}
	for i := 0; i < 16; i++ {
		d := ifaceData{}
		d.Size = uint32(unsafe.Sizeof(d))
		if r, _, _ := procSetupDiEnumDeviceInterfaces.Call(set, 0, uintptr(unsafe.Pointer(&vddAdapterGUID)), uintptr(i), uintptr(unsafe.Pointer(&d))); r == 0 {
			break
		}
		buf := make([]uint16, 1024) // SP_DEVICE_INTERFACE_DETAIL_DATA_W: cbSize (4 byte) + đường dẫn
		*(*uint32)(unsafe.Pointer(&buf[0])) = 8
		if r, _, _ := procSetupDiGetDeviceInterfaceDtl.Call(set, uintptr(unsafe.Pointer(&d)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)*2), 0, 0); r == 0 {
			continue
		}
		h, err := syscall.CreateFile(&buf[2], syscall.GENERIC_READ|syscall.GENERIC_WRITE, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil,
			syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL|0x20000000|syscall.FILE_FLAG_OVERLAPPED|0x80000000, 0) // NO_BUFFERING | WRITE_THROUGH
		if err == nil && h != syscall.InvalidHandle {
			return h, nil
		}
	}
	return 0, fmt.Errorf("chưa cài màn hình ảo (Parsec Virtual Display Driver) – chạy lại bộ cài TailDesk và chọn mục “Màn hình ảo”")
}

func vddIoctl(h syscall.Handle, code uint32, data []byte) (uint32, error) {
	var in [32]byte
	copy(in[:], data)
	ev, _, _ := procCreateEventW.Call(0, 1, 0, 0)
	if ev == 0 {
		return 0, fmt.Errorf("CreateEvent")
	}
	defer syscall.CloseHandle(syscall.Handle(ev))
	ov := syscall.Overlapped{HEvent: syscall.Handle(ev)}
	var out, n uint32
	err := syscall.DeviceIoControl(h, code, &in[0], uint32(len(in)), (*byte)(unsafe.Pointer(&out)), 4, &n, &ov)
	if err != nil && err != syscall.ERROR_IO_PENDING {
		return 0, err
	}
	if r, _ := syscall.WaitForSingleObject(syscall.Handle(ev), 5000); r != 0 {
		return 0, fmt.Errorf("driver màn hình ảo không phản hồi")
	}
	if r, _, e := procGetOverlappedResult.Call(uintptr(h), uintptr(unsafe.Pointer(&ov)), uintptr(unsafe.Pointer(&n)), 0); r == 0 {
		return 0, e
	}
	return out, nil
}

// VirtualDisplayAvailable cho biết driver màn hình ảo đã cài chưa.
func VirtualDisplayAvailable() bool {
	h, err := vddOpen()
	if err != nil {
		return false
	}
	syscall.CloseHandle(h)
	return true
}

// VirtualDisplay là một màn hình ảo đang cắm vào máy.
type VirtualDisplay struct {
	Device string // tên thiết bị hiển thị, ví dụ \\.\DISPLAY5
	mu     sync.Mutex
	h      syscall.Handle
	idx    uint32
	stop   chan struct{}
	once   sync.Once
}

// AddVirtualDisplay cắm thêm một màn hình ảo kích thước w×h, tần số hz và chờ Windows nhận.
func AddVirtualDisplay(w, h, hz int) (*VirtualDisplay, error) {
	dev, err := vddOpen()
	if err != nil {
		return nil, err
	}
	// Đăng ký độ phân giải riêng của thiết bị (driver đọc khi cắm màn hình). Cần quyền Admin; nếu không ghi được,
	// màn hình vẫn được tạo với độ phân giải chuẩn gần nhất.
	for k, v := range map[string]int{"width": w, "height": h, "hz": hz} {
		c := exec.Command("reg.exe", "add", `HKLM\SOFTWARE\Parsec\vdd\0`, "/v", k, "/t", "REG_DWORD", "/d", fmt.Sprint(v), "/f")
		ConfigureCmd(c)
		c.Run()
	}
	before := map[string]bool{}
	if ms, err := ListMonitors(); err == nil {
		for _, m := range ms {
			before[m.Device] = true
		}
	}
	idx, err := vddIoctl(dev, vddIoctlAdd, nil)
	if err != nil {
		syscall.CloseHandle(dev)
		return nil, fmt.Errorf("không tạo được màn hình ảo: %v", err)
	}
	v := &VirtualDisplay{h: dev, idx: idx, stop: make(chan struct{})}
	vddIoctl(dev, vddIoctlUpdate, nil)
	go func() { // driver tự rút màn hình nếu không được "ping" đều đặn
		t := time.NewTicker(80 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-v.stop:
				return
			case <-t.C:
				v.mu.Lock()
				vddIoctl(v.h, vddIoctlUpdate, nil)
				v.mu.Unlock()
			}
		}
	}()
	deadline := time.Now().Add(8 * time.Second)
	for v.Device == "" && time.Now().Before(deadline) {
		time.Sleep(250 * time.Millisecond)
		if ms, err := ListMonitors(); err == nil {
			for _, m := range ms {
				if !before[m.Device] {
					v.Device = m.Device
				}
			}
		}
	}
	if v.Device == "" {
		v.Remove()
		return nil, fmt.Errorf("Windows không nhận màn hình ảo. Hãy kiểm tra Cài đặt hiển thị đang ở chế độ “Mở rộng”")
	}
	if !setDisplayMode(v.Device, w, h, hz) {
		setDisplayMode(v.Device, w, h, 0)
	}
	time.Sleep(600 * time.Millisecond) // chờ Windows áp dụng độ phân giải
	return v, nil
}

// Remove rút màn hình ảo khỏi máy.
func (v *VirtualDisplay) Remove() {
	if v == nil {
		return
	}
	v.once.Do(func() {
		close(v.stop)
		v.mu.Lock()
		defer v.mu.Unlock()
		vddIoctl(v.h, vddIoctlRemove, []byte{byte(v.idx >> 8), byte(v.idx)}) // chỉ số 16 bit, byte cao trước
		vddIoctl(v.h, vddIoctlUpdate, nil)
		syscall.CloseHandle(v.h)
	})
}

// setDisplayMode đổi độ phân giải của một màn hình (hz = 0: giữ tần số hiện tại).
func setDisplayMode(device string, w, h, hz int) bool {
	var dm [220]byte // DEVMODEW
	*(*uint16)(unsafe.Pointer(&dm[68])) = 220
	fields := uint32(0x80000 | 0x100000) // DM_PELSWIDTH | DM_PELSHEIGHT
	*(*uint32)(unsafe.Pointer(&dm[172])) = uint32(w)
	*(*uint32)(unsafe.Pointer(&dm[176])) = uint32(h)
	if hz > 0 {
		fields |= 0x400000 // DM_DISPLAYFREQUENCY
		*(*uint32)(unsafe.Pointer(&dm[184])) = uint32(hz)
	}
	*(*uint32)(unsafe.Pointer(&dm[72])) = fields
	name, _ := syscall.UTF16PtrFromString(device)
	r, _, _ := procChangeDisplaySettingsExW.Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&dm[0])), 0, 1 /*CDS_UPDATEREGISTRY*/, 0)
	return int32(r) == 0
}

// ---------- Tắt/bật lại màn hình vật lý (chế độ "chỉ dùng màn hình ảo") ----------

var procEnumDisplaySettingsExW = user32.NewProc("EnumDisplaySettingsExW")

// SavedDisplay là cấu hình của một màn hình trước khi bị tắt.
type SavedDisplay struct {
	Device string
	mode   [220]byte // DEVMODEW
}

const (
	cdsUpdateRegistry = 0x1
	cdsSetPrimary     = 0x10
	cdsNoReset        = 0x10000000
	dmPosition        = 0x20
)

func currentMode(device string) ([220]byte, bool) {
	var dm [220]byte
	*(*uint16)(unsafe.Pointer(&dm[68])) = 220
	name, _ := syscall.UTF16PtrFromString(device)
	r, _, _ := procEnumDisplaySettingsExW.Call(uintptr(unsafe.Pointer(name)), 0xFFFFFFFF /*ENUM_CURRENT_SETTINGS*/, uintptr(unsafe.Pointer(&dm[0])), 0)
	return dm, r != 0
}

func applyMode(device string, dm *[220]byte, flags uintptr) {
	name, _ := syscall.UTF16PtrFromString(device)
	procChangeDisplaySettingsExW.Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&dm[0])), 0, flags, 0)
}

// DisableOtherDisplays đặt màn hình keep làm màn hình chính và tắt mọi màn hình khác.
// Trả về cấu hình cũ để bật lại bằng RestoreDisplays.
func DisableOtherDisplays(keep string) []SavedDisplay {
	ms, err := ListMonitors()
	if err != nil {
		return nil
	}
	var saved []SavedDisplay
	for _, m := range ms {
		if m.Device == keep {
			continue
		}
		if dm, ok := currentMode(m.Device); ok {
			saved = append(saved, SavedDisplay{Device: m.Device, mode: dm})
		}
	}
	if len(saved) == 0 {
		return nil
	}
	if dm, ok := currentMode(keep); ok {
		*(*uint32)(unsafe.Pointer(&dm[72])) |= dmPosition
		*(*int32)(unsafe.Pointer(&dm[76])) = 0
		*(*int32)(unsafe.Pointer(&dm[80])) = 0
		applyMode(keep, &dm, cdsSetPrimary|cdsUpdateRegistry|cdsNoReset)
	}
	for _, s := range saved {
		var off [220]byte // rộng = cao = 0 nghĩa là tách màn hình khỏi desktop
		*(*uint16)(unsafe.Pointer(&off[68])) = 220
		*(*uint32)(unsafe.Pointer(&off[72])) = dmPosition | 0x80000 | 0x100000
		applyMode(s.Device, &off, cdsUpdateRegistry|cdsNoReset)
	}
	procChangeDisplaySettingsExW.Call(0, 0, 0, 0, 0) // áp dụng tất cả cùng lúc
	return saved
}

// RestoreDisplays bật lại các màn hình đã tắt. Windows thường tự bật lại khi màn hình ảo bị rút;
// hàm này chỉ can thiệp khi vẫn còn màn hình chưa hoạt động trở lại.
func RestoreDisplays(saved []SavedDisplay) {
	if len(saved) == 0 {
		return
	}
	active := map[string]bool{}
	if ms, err := ListMonitors(); err == nil {
		for _, m := range ms {
			active[m.Device] = true
		}
	}
	missing := false
	for _, s := range saved {
		if !active[s.Device] {
			missing = true
		}
	}
	if !missing {
		return
	}
	for _, s := range saved {
		dm := s.mode
		*(*uint32)(unsafe.Pointer(&dm[72])) |= dmPosition | 0x80000 | 0x100000
		flags := uintptr(cdsUpdateRegistry | cdsNoReset)
		if *(*int32)(unsafe.Pointer(&dm[76])) == 0 && *(*int32)(unsafe.Pointer(&dm[80])) == 0 {
			flags |= cdsSetPrimary
		}
		applyMode(s.Device, &dm, flags)
	}
	procChangeDisplaySettingsExW.Call(0, 0, 0, 0, 0)
}
