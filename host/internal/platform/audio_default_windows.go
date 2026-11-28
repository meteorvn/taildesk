//go:build windows

package platform

import (
	"fmt"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

// Đổi micro mặc định của Windows sang micro ảo trong lúc dùng micro của thiết bị, để mọi ứng dụng
// đang dùng "micro mặc định" nhận tiếng từ thiết bị mà không phải chọn lại trong từng ứng dụng.
//
// Windows không có API công khai để đổi thiết bị mặc định; IPolicyConfig là giao diện mà chính bảng
// Sound của Windows dùng, ổn định từ Windows 7 đến nay.
var (
	clsidPolicyConfig = guid{0x870af99c, 0x171d, 0x4f9e, [8]byte{0xaf, 0x0d, 0xe6, 0x3d, 0xf4, 0x0c, 0x2b, 0xc9}}
	iidIPolicyConfig  = guid{0xf8679f50, 0x850a, 0x41cf, [8]byte{0x9c, 0x72, 0x43, 0x0f, 0x29, 0x02, 0x90, 0xc8}}
)

// VirtualMicCaptureNames: đầu thu của micro ảo (ứng dụng thu tiếng từ đây).
var VirtualMicCaptureNames = []string{"CABLE Output"}

// DefaultMic ghi lại micro mặc định trước khi đổi, để trả lại sau.
type DefaultMic struct {
	Console string `json:"console"` // dùng chung
	Comm    string `json:"comm"`    // dùng cho gọi điện/họp
}

const (
	eCapture        = 1
	eConsole        = 0
	eMultimedia     = 1
	eCommunications = 2
)

func deviceID(dev uintptr) string {
	var p uintptr
	if int32(comCall(dev, 5, uintptr(unsafe.Pointer(&p)))) < 0 || p == 0 { // IMMDevice::GetId
		return ""
	}
	defer procCoTaskMemFree.Call(p)
	var u []uint16
	for i := 0; i < 1024; i++ {
		c := *(*uint16)(unsafe.Pointer(p + uintptr(i*2)))
		if c == 0 {
			break
		}
		u = append(u, c)
	}
	return syscall.UTF16ToString(u)
}

func defaultCaptureID(enum uintptr, role int) string {
	var dev uintptr
	if int32(comCall(enum, 4, eCapture, uintptr(role), uintptr(unsafe.Pointer(&dev)))) < 0 || dev == 0 {
		return ""
	}
	defer comRelease(dev)
	return deviceID(dev)
}

// findCaptureDevice tìm micro có tên chứa một trong các chuỗi cho trước.
func findCaptureDevice(enum uintptr, names []string) (id, name string) {
	var coll uintptr
	if int32(comCall(enum, 3, eCapture, 1 /*DEVICE_STATE_ACTIVE*/, uintptr(unsafe.Pointer(&coll)))) < 0 {
		return "", ""
	}
	defer comRelease(coll)
	var n uint32
	comCall(coll, 3, uintptr(unsafe.Pointer(&n)))
	for i := uint32(0); i < n; i++ {
		var dev uintptr
		if int32(comCall(coll, 4, uintptr(i), uintptr(unsafe.Pointer(&dev)))) < 0 {
			continue
		}
		nm := deviceName(dev)
		did := deviceID(dev)
		comRelease(dev)
		for _, want := range names {
			if strings.Contains(strings.ToLower(nm), strings.ToLower(want)) {
				return did, nm
			}
		}
	}
	return "", ""
}

func setDefaultEndpoint(id string, roles ...int) error {
	if id == "" {
		return nil
	}
	var pc uintptr
	hr, _, _ := procCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidPolicyConfig)), 0, 0x17, uintptr(unsafe.Pointer(&iidIPolicyConfig)), uintptr(unsafe.Pointer(&pc)))
	if int32(hr) < 0 || pc == 0 {
		return fmt.Errorf("Windows không cho đổi thiết bị mặc định (PolicyConfig 0x%08x)", uint32(hr))
	}
	defer comRelease(pc)
	p, err := syscall.UTF16PtrFromString(id)
	if err != nil {
		return err
	}
	for _, role := range roles {
		if hr := comCall(pc, 13, uintptr(unsafe.Pointer(p)), uintptr(role)); int32(hr) < 0 { // IPolicyConfig::SetDefaultEndpoint
			return fmt.Errorf("SetDefaultEndpoint 0x%08x", uint32(hr))
		}
	}
	return nil
}

// UseVirtualMicAsDefault đặt micro ảo làm micro mặc định của Windows.
// Trả về micro mặc định trước đó (nil nếu micro ảo vốn đã là mặc định) và tên micro ảo.
func UseVirtualMicAsDefault() (prev *DefaultMic, name string, err error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	enum, err := newEnumerator()
	if err != nil {
		return nil, "", err
	}
	defer comRelease(enum)
	id, name := findCaptureDevice(enum, VirtualMicCaptureNames)
	if id == "" {
		return nil, "", fmt.Errorf("không thấy micro “CABLE Output” (VB-CABLE chưa cài hoặc đang bị tắt trong Windows)")
	}
	cur := DefaultMic{Console: defaultCaptureID(enum, eConsole), Comm: defaultCaptureID(enum, eCommunications)}
	if cur.Console == id && cur.Comm == id {
		return nil, name, nil
	}
	if err := setDefaultEndpoint(id, eConsole, eMultimedia, eCommunications); err != nil {
		return nil, name, err
	}
	// Chỉ nhớ những gì khác micro ảo, để lúc trả lại không "trả" về chính micro ảo.
	if cur.Console == id {
		cur.Console = ""
	}
	if cur.Comm == id {
		cur.Comm = ""
	}
	return &cur, name, nil
}

// RestoreDefaultMic trả lại micro mặc định đã ghi nhớ.
func RestoreDefaultMic(prev *DefaultMic) error {
	if prev == nil {
		return nil
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	enum, err := newEnumerator() // gọi CoInitializeEx cho luồng này
	if err != nil {
		return err
	}
	comRelease(enum)
	if err := setDefaultEndpoint(prev.Console, eConsole, eMultimedia); err != nil {
		return err
	}
	return setDefaultEndpoint(prev.Comm, eCommunications)
}
