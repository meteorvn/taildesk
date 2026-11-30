//go:build windows

package platform

import (
	"fmt"
	"os/exec"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// Màn hình ảo qua Parsec Virtual Display Driver (cài riêng bằng bộ cài TailDesk).
// Giao thức điều khiển theo dự án mã nguồn mở nomi-san/parsec-vdd:
//   - mở thiết bị một lần, giữ nguyên tay nắm (handle) suốt thời gian còn màn hình ảo;
//   - "ping" driver đều đặn, nếu không driver tự rút mọi màn hình sau khoảng 1 giây.
var (
	setupapi                         = syscall.NewLazyDLL("setupapi.dll")
	procSetupDiGetClassDevsW         = setupapi.NewProc("SetupDiGetClassDevsW")
	procSetupDiEnumDeviceInterfaces  = setupapi.NewProc("SetupDiEnumDeviceInterfaces")
	procSetupDiGetDeviceInterfaceDtl = setupapi.NewProc("SetupDiGetDeviceInterfaceDetailW")
	procSetupDiDestroyDeviceInfoList = setupapi.NewProc("SetupDiDestroyDeviceInfoList")
	procCreateEventW                 = kernel32.NewProc("CreateEventW")
	procDeviceIoControl              = kernel32.NewProc("DeviceIoControl")
	procGetOverlappedResultEx        = kernel32.NewProc("GetOverlappedResultEx")
	procChangeDisplaySettingsExW     = user32.NewProc("ChangeDisplaySettingsExW")
	procEnumDisplaySettingsExW       = user32.NewProc("EnumDisplaySettingsExW")
	procSetDisplayConfig             = user32.NewProc("SetDisplayConfig")

	vddAdapterGUID = guid{0x00b41627, 0x04c4, 0x429e, [8]byte{0xa2, 0x6e, 0x02, 0x65, 0xcf, 0x50, 0xc8, 0xfa}}
)

const (
	vddIoctlAdd    = 0x0022e004
	vddIoctlRemove = 0x0022a008
	vddIoctlUpdate = 0x0022a00c

	vddPingEvery = 50 * time.Millisecond
)

type vddIface struct {
	Size     uint32
	GUID     guid
	Flags    uint32
	Reserved uintptr
}

// vddPaths liệt kê đường dẫn thiết bị của driver (rỗng = chưa cài driver). Không mở thiết bị.
func vddPaths() [][]uint16 {
	if setupapi.Load() != nil {
		return nil
	}
	set, _, _ := procSetupDiGetClassDevsW.Call(uintptr(unsafe.Pointer(&vddAdapterGUID)), 0, 0, 0x02|0x10) // PRESENT | DEVICEINTERFACE
	if set == 0 || set == ^uintptr(0) {
		return nil
	}
	defer procSetupDiDestroyDeviceInfoList.Call(set)
	var out [][]uint16
	for i := 0; i < 16; i++ {
		d := vddIface{}
		d.Size = uint32(unsafe.Sizeof(d))
		if r, _, _ := procSetupDiEnumDeviceInterfaces.Call(set, 0, uintptr(unsafe.Pointer(&vddAdapterGUID)), uintptr(i), uintptr(unsafe.Pointer(&d))); r == 0 {
			break
		}
		buf := make([]uint16, 1024) // SP_DEVICE_INTERFACE_DETAIL_DATA_W: cbSize (4 byte) + đường dẫn
		*(*uint32)(unsafe.Pointer(&buf[0])) = 8
		if r, _, _ := procSetupDiGetDeviceInterfaceDtl.Call(set, uintptr(unsafe.Pointer(&d)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)*2), 0, 0); r != 0 {
			out = append(out, buf[2:])
		}
	}
	return out
}

func vddOpen() (syscall.Handle, error) {
	for _, p := range vddPaths() {
		h, err := syscall.CreateFile(&p[0], syscall.GENERIC_READ|syscall.GENERIC_WRITE, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil,
			syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL|0x20000000|syscall.FILE_FLAG_OVERLAPPED|0x80000000, 0) // NO_BUFFERING | WRITE_THROUGH
		if err == nil && h != syscall.InvalidHandle {
			return h, nil
		}
	}
	return 0, fmt.Errorf("chưa cài màn hình ảo (Parsec Virtual Display Driver) – chạy lại bộ cài TailDesk và chọn mục “Màn hình ảo”")
}

// vddIoctl gửi một lệnh tới driver, đúng cách gọi của bản tham chiếu: vùng đệm vào 32 byte,
// kết quả 4 byte, gọi kiểu overlapped và chờ tối đa 5 giây.
func vddIoctl(h syscall.Handle, code uint32, data []byte) (uint32, error) {
	in := new([32]byte)
	copy(in[:], data)
	out, n, ov := new(uint32), new(uint32), new(syscall.Overlapped)
	ev, _, _ := procCreateEventW.Call(0, 1, 0, 0)
	if ev == 0 {
		return 0, fmt.Errorf("CreateEvent thất bại")
	}
	defer syscall.CloseHandle(syscall.Handle(ev))
	ov.HEvent = syscall.Handle(ev)
	r, _, e := procDeviceIoControl.Call(uintptr(h), uintptr(code), uintptr(unsafe.Pointer(in)), 32,
		uintptr(unsafe.Pointer(out)), 4, 0, uintptr(unsafe.Pointer(ov)))
	if r == 0 && e != syscall.ERROR_IO_PENDING {
		return 0, fmt.Errorf("DeviceIoControl: %v", e)
	}
	// Trả về ngay nếu lệnh đã xong; chỉ chờ khi driver còn đang xử lý.
	if r, _, e := procGetOverlappedResultEx.Call(uintptr(h), uintptr(unsafe.Pointer(ov)), uintptr(unsafe.Pointer(n)), 5000, 0); r == 0 {
		return 0, fmt.Errorf("driver không trả lời: %v", e)
	}
	res := *out
	runtime.KeepAlive(in)
	runtime.KeepAlive(ov)
	return res, nil
}

// VirtualDisplayAvailable cho biết driver màn hình ảo đã cài chưa (không mở thiết bị).
func VirtualDisplayAvailable() bool { return len(vddPaths()) > 0 }

// ---------- Bộ quản lý: một tay nắm + một luồng riêng lo mọi lệnh và ping ----------

var vddAddMu sync.Mutex

var vdd struct {
	mu    sync.Mutex
	reqs  chan func(h syscall.Handle) // nil khi luồng chưa chạy
	live  map[uint32]*VirtualDisplay  // chỉ số trong driver → màn hình đang giữ
	stats struct {
		sync.Mutex
		pings, fails int
		lastErr      string
	}
}

func vddLoop(h syscall.Handle, reqs chan func(h syscall.Handle)) {
	runtime.LockOSThread() // mọi lệnh tới driver đi từ đúng một luồng hệ điều hành
	defer runtime.UnlockOSThread()
	t := time.NewTicker(vddPingEvery)
	defer t.Stop()
	for {
		select {
		case fn, ok := <-reqs:
			if !ok {
				syscall.CloseHandle(h)
				return
			}
			fn(h)
		case <-t.C:
			_, err := vddIoctl(h, vddIoctlUpdate, nil)
			vdd.stats.Lock()
			vdd.stats.pings++
			if err != nil {
				vdd.stats.fails++
				vdd.stats.lastErr = err.Error()
			}
			vdd.stats.Unlock()
		}
	}
}

// vddRun chạy fn trên luồng của driver và chờ xong. Phải giữ vdd.mu khi gọi.
func vddRun(fn func(h syscall.Handle)) {
	done := make(chan struct{})
	vdd.reqs <- func(h syscall.Handle) { fn(h); close(done) }
	<-done
}

func vddPingInfo() string {
	vdd.stats.Lock()
	defer vdd.stats.Unlock()
	s := fmt.Sprintf("đã ping %d lần, lỗi %d lần", vdd.stats.pings, vdd.stats.fails)
	if vdd.stats.lastErr != "" {
		s += " (" + vdd.stats.lastErr + ")"
	}
	return s
}

// VirtualDisplay là một màn hình ảo đang cắm vào máy.
type VirtualDisplay struct {
	Device string // tên thiết bị hiển thị, ví dụ \\.\DISPLAY5
	idx    uint32
	dead   bool // driver đã tự rút (hoặc chỉ số đã được cấp lại cho màn hình khác)
	once   sync.Once
}

func deviceActive(device string) bool {
	ms, err := ListMonitors()
	if err != nil {
		return false
	}
	for _, m := range ms {
		if m.Device == device {
			return true
		}
	}
	return false
}

// AddVirtualDisplay cắm thêm một màn hình ảo kích thước w×h, tần số hz, chờ Windows nhận
// và kiểm tra màn hình còn tồn tại sau hơn 1,5 giây. logf ghi lại từng bước để tiện tìm lỗi.
func AddVirtualDisplay(w, h, hz int, logf func(string, ...any)) (*VirtualDisplay, error) {
	// Hai phiên cùng tạo màn hình ảo một lúc sẽ giẫm lên nhau (cùng khoá đăng ký, cùng so danh sách màn hình): xếp hàng.
	vddAddMu.Lock()
	defer vddAddMu.Unlock()
	// Driver đôi khi không nhận lệnh cắm ở lần đầu (vừa rút màn hình của phiên trước, vừa thức dậy…).
	// Mỗi lần thử lại đều mở lại kết nối tới driver từ đầu.
	var v *VirtualDisplay
	var err error
	for attempt := 1; attempt <= 3; attempt++ {
		if v, err = addVirtualDisplayOnce(w, h, hz, logf); err == nil {
			if attempt > 1 {
				logf("Màn hình ảo: tạo được ở lần thử thứ %d", attempt)
			}
			return v, nil
		}
		logf("Màn hình ảo: lần thử %d không được: %v", attempt, err)
		if attempt < 3 {
			time.Sleep(time.Duration(attempt) * 800 * time.Millisecond)
		}
	}
	return nil, err
}

func addVirtualDisplayOnce(w, h, hz int, logf func(string, ...any)) (*VirtualDisplay, error) {
	// Đăng ký độ phân giải riêng của thiết bị (driver đọc khi cắm màn hình). Cần quyền Admin; nếu không ghi được,
	// màn hình vẫn được tạo với độ phân giải chuẩn gần nhất.
	regOK := true
	for k, v := range map[string]int{"width": w, "height": h, "hz": hz} {
		c := exec.Command("reg.exe", "add", `HKLM\SOFTWARE\Parsec\vdd\0`, "/v", k, "/t", "REG_DWORD", "/d", fmt.Sprint(v), "/f")
		ConfigureCmd(c)
		if c.Run() != nil {
			regOK = false
		}
	}
	before := map[string]bool{}
	if ms, err := ListMonitors(); err == nil {
		for _, m := range ms {
			before[m.Device] = true
		}
	}

	vdd.mu.Lock()
	if vdd.reqs == nil {
		dev, err := vddOpen()
		if err != nil {
			vdd.mu.Unlock()
			return nil, err
		}
		vdd.reqs = make(chan func(h syscall.Handle))
		vdd.live = map[uint32]*VirtualDisplay{}
		vdd.stats.Lock()
		vdd.stats.pings, vdd.stats.fails, vdd.stats.lastErr = 0, 0, ""
		vdd.stats.Unlock()
		go vddLoop(dev, vdd.reqs)
	}
	var idx uint32
	var err error
	vddRun(func(h syscall.Handle) {
		idx, err = vddIoctl(h, vddIoctlAdd, nil)
		vddIoctl(h, vddIoctlUpdate, nil)
	})
	if err != nil || idx > 64 {
		vddStopIfIdleLocked()
		vdd.mu.Unlock()
		return nil, fmt.Errorf("driver không tạo được màn hình ảo (%v, chỉ số %d)", err, int32(idx))
	}
	if old := vdd.live[idx]; old != nil {
		old.dead = true // driver đã rút màn hình cũ và cấp lại chỉ số này
	}
	v := &VirtualDisplay{idx: idx}
	vdd.live[idx] = v
	vdd.mu.Unlock()
	added := time.Now()
	logf("Màn hình ảo: driver đã cắm màn hình số %d (yêu cầu %d×%d@%d, ghi độ phân giải riêng: %v)", idx, w, h, hz, regOK)

	find := func() string {
		if ms, err := ListMonitors(); err == nil {
			for _, m := range ms {
				if !before[m.Device] {
					return m.Device
				}
			}
		}
		return ""
	}
	forced := false
	for v.Device == "" && time.Since(added) < 8*time.Second {
		time.Sleep(200 * time.Millisecond)
		v.Device = find()
		if v.Device == "" && !forced && time.Since(added) > 2500*time.Millisecond {
			// Windows nhận màn hình nhưng chưa đưa vào desktop (đang ở chế độ "chỉ 1 màn hình"/"nhân đôi") → chuyển sang Mở rộng.
			forced = true
			r, _, _ := procSetDisplayConfig.Call(0, 0, 0, 0, 0x04|0x80) // SDC_TOPOLOGY_EXTEND | SDC_APPLY
			logf("Màn hình ảo: chưa thấy trên desktop, chuyển Windows sang chế độ Mở rộng (kết quả %d)", int32(r))
		}
	}
	if v.Device == "" {
		v.Remove()
		return nil, fmt.Errorf("Windows không đưa màn hình ảo vào desktop sau 8 giây (%s)", vddPingInfo())
	}
	logf("Màn hình ảo: Windows nhận là %s sau %d ms", v.Device, time.Since(added).Milliseconds())
	if !setDisplayMode(v.Device, w, h, hz) && !setDisplayMode(v.Device, w, h, 0) {
		logf("Màn hình ảo: không đặt được độ phân giải %d×%d, dùng độ phân giải mặc định của driver", w, h)
	}
	// Driver tự rút màn hình sau ~1 giây nếu ping không tới nơi → chờ qua mốc đó rồi mới báo thành công.
	if d := 1700*time.Millisecond - time.Since(added); d > 0 {
		time.Sleep(d)
	}
	time.Sleep(300 * time.Millisecond)
	if !deviceActive(v.Device) {
		info := vddPingInfo()
		v.dead = true
		v.Remove()
		return nil, fmt.Errorf("driver đã tự rút màn hình ảo sau %d ms (%s)", time.Since(added).Milliseconds(), info)
	}
	logf("Màn hình ảo: ổn định sau %d ms (%s)", time.Since(added).Milliseconds(), vddPingInfo())
	return v, nil
}

// Alive cho biết màn hình ảo còn trên desktop không.
func (v *VirtualDisplay) Alive() bool { return v != nil && !v.dead && deviceActive(v.Device) }

func vddStopIfIdleLocked() {
	if len(vdd.live) == 0 && vdd.reqs != nil {
		close(vdd.reqs) // luồng driver đóng tay nắm rồi thoát
		vdd.reqs = nil
	}
}

// Remove rút màn hình ảo khỏi máy.
func (v *VirtualDisplay) Remove() {
	if v == nil {
		return
	}
	v.once.Do(func() {
		vdd.mu.Lock()
		defer vdd.mu.Unlock()
		if vdd.reqs == nil {
			return
		}
		if vdd.live[v.idx] == v {
			delete(vdd.live, v.idx)
			if !v.dead { // không gửi lệnh rút nếu chỉ số này có thể đã thuộc về màn hình khác
				vddRun(func(h syscall.Handle) {
					vddIoctl(h, vddIoctlRemove, []byte{byte(v.idx >> 8), byte(v.idx)}) // chỉ số 16 bit, byte cao trước
					vddIoctl(h, vddIoctlUpdate, nil)
				})
			}
		}
		vddStopIfIdleLocked()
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

// DisableOtherDisplays giữ lại các màn hình trong keep (màn hình đầu tiên làm màn hình chính, đặt ở gốc toạ độ;
// các màn hình giữ lại còn lại xếp nối tiếp bên phải) và tắt mọi màn hình khác. Trả về cấu hình cũ của các màn hình
// vừa tắt để bật lại bằng RestoreDisplays. Không làm gì nếu màn hình giữ lại không còn trên desktop.
func DisableOtherDisplays(keep ...string) []SavedDisplay {
	ms, err := ListMonitors()
	if err != nil || len(keep) == 0 {
		return nil
	}
	isKeep := map[string]bool{}
	for _, k := range keep {
		isKeep[k] = true
	}
	found := 0
	var saved []SavedDisplay
	for _, m := range ms {
		if isKeep[m.Device] {
			found++
			continue
		}
		if dm, ok := currentMode(m.Device); ok {
			saved = append(saved, SavedDisplay{Device: m.Device, mode: dm})
		}
	}
	if found != len(isKeep) || len(saved) == 0 {
		return nil // tuyệt đối không tắt màn hình thật khi màn hình ảo không sẵn sàng
	}
	x := int32(0)
	for i, k := range keep {
		km, ok := currentMode(k)
		if !ok {
			return nil
		}
		*(*uint32)(unsafe.Pointer(&km[72])) |= dmPosition
		*(*int32)(unsafe.Pointer(&km[76])) = x
		*(*int32)(unsafe.Pointer(&km[80])) = 0
		flags := uintptr(cdsUpdateRegistry | cdsNoReset)
		if i == 0 {
			flags |= cdsSetPrimary
		}
		applyMode(k, &km, flags)
		x += int32(*(*uint32)(unsafe.Pointer(&km[172]))) // dmPelsWidth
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

func allActive(saved []SavedDisplay) bool {
	active := map[string]bool{}
	if ms, err := ListMonitors(); err == nil {
		for _, m := range ms {
			active[m.Device] = true
		}
	}
	for _, s := range saved {
		if !active[s.Device] {
			return false
		}
	}
	return true
}

// RestoreDisplays bật lại các màn hình đã tắt. Thử lần lượt, dừng ngay khi mọi màn hình đã hoạt động:
// (1) Windows tự bật lại khi màn hình ảo bị rút; (2) yêu cầu Windows dùng cấu hình đã nhớ cho các
// màn hình đang cắm; (3) đặt lại đúng cấu hình đã lưu trước khi tắt.
func RestoreDisplays(saved []SavedDisplay) {
	if len(saved) == 0 || allActive(saved) {
		return
	}
	procSetDisplayConfig.Call(0, 0, 0, 0, 0x0F|0x80) // SDC_USE_DATABASE_CURRENT | SDC_APPLY
	time.Sleep(1500 * time.Millisecond)
	if allActive(saved) {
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
	time.Sleep(1500 * time.Millisecond)
	if !allActive(saved) {
		procSetDisplayConfig.Call(0, 0, 0, 0, 0x04|0x80) // cuối cùng: chế độ Mở rộng với mọi màn hình đang cắm
	}
}
