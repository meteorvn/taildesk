//go:build windows

package platform

import (
	"fmt"
	"sync/atomic"
	"syscall"
	"unsafe"
)

var iidIDXGIFactory1 = guid{0x770aae78, 0xf26f, 0x4dba, [8]byte{0xa8, 0x29, 0x25, 0x3c, 0x83, 0xd1, 0xb3, 0x87}}

type dxgiAdapterDesc1 struct {
	Description           [128]uint16
	VendorID              uint32
	DeviceID              uint32
	SubSysID              uint32
	Revision              uint32
	DedicatedVideoMemory  uintptr
	DedicatedSystemMemory uintptr
	SharedSystemMemory    uintptr
	LuidLow               uint32
	LuidHigh              int32
	Flags                 uint32
}

type dxgiOutputDesc struct {
	DeviceName         [32]uint16
	DesktopCoordinates rect
	AttachedToDesktop  int32
	Rotation           uint32
	Monitor            uintptr
}

// ListMonitors liệt kê màn hình theo đúng thứ tự adapter/output mà ddagrab (FFmpeg) dùng.
func ListMonitors() ([]Monitor, error) {
	if err := procCreateDXGIFactory1.Find(); err != nil {
		return nil, err
	}
	var factory uintptr
	hr, _, _ := procCreateDXGIFactory1.Call(uintptr(unsafe.Pointer(&iidIDXGIFactory1)), uintptr(unsafe.Pointer(&factory)))
	if int32(hr) < 0 || factory == 0 {
		return nil, fmt.Errorf("CreateDXGIFactory1 lỗi 0x%x", uint32(hr))
	}
	defer comRelease(factory)

	var out []Monitor
	bestVendor, bestMB := "", 0
	defer func() {
		if bestVendor != "" {
			gpuBest.Store(gpuInfo{bestVendor, bestMB})
		}
	}()
	for ai := 0; ai < 16; ai++ {
		var adapter uintptr
		if int32(comCall(factory, 12, uintptr(ai), uintptr(unsafe.Pointer(&adapter)))) < 0 || adapter == 0 {
			break // DXGI_ERROR_NOT_FOUND
		}
		var ad dxgiAdapterDesc1
		comCall(adapter, 10, uintptr(unsafe.Pointer(&ad)))
		gpuName := syscall.UTF16ToString(ad.Description[:])
		if v, mb := vendorName(ad.VendorID), int(uint64(ad.DedicatedVideoMemory)>>20); v != "other" && (mb > bestMB || bestVendor == "") {
			bestVendor, bestMB = v, mb
		}
		for oi := 0; oi < 16; oi++ {
			var output uintptr
			if int32(comCall(adapter, 7, uintptr(oi), uintptr(unsafe.Pointer(&output)))) < 0 || output == 0 {
				break
			}
			var od dxgiOutputDesc
			comCall(output, 7, uintptr(unsafe.Pointer(&od)))
			comRelease(output)
			if od.AttachedToDesktop == 0 {
				continue
			}
			r := od.DesktopCoordinates
			m := Monitor{
				Index:   len(out),
				Adapter: ai,
				Output:  oi,
				Device:  syscall.UTF16ToString(od.DeviceName[:]),
				X:       int(r.Left), Y: int(r.Top),
				W: int(r.Right - r.Left), H: int(r.Bottom - r.Top),
				Primary: r.Left == 0 && r.Top == 0,
				Vendor:  vendorName(ad.VendorID),
				GPU:     gpuName,
			}
			m.Name = fmt.Sprintf("Màn hình %d", m.Index+1)
			out = append(out, m)
		}
		comRelease(adapter)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("không tìm thấy màn hình nào")
	}
	return out, nil
}

type gpuInfo struct {
	vendor string
	mb     int
}

var gpuBest atomic.Value

// GPUInfo: hãng và bộ nhớ riêng (MB) của card đồ hoạ mạnh nhất trên máy (đọc ở lần liệt kê màn hình gần nhất).
func GPUInfo() (vendor string, memMB int) {
	if g, ok := gpuBest.Load().(gpuInfo); ok {
		return g.vendor, g.mb
	}
	return "", 0
}

func vendorName(id uint32) string {
	switch id {
	case 0x10DE:
		return "nvidia"
	case 0x8086:
		return "intel"
	case 0x1002, 0x1022:
		return "amd"
	}
	return "other"
}

// VirtualScreen trả về hình chữ nhật bao toàn bộ các màn hình.
func VirtualScreen() (x, y, w, h int) {
	gx, _, _ := procGetSystemMetrics.Call(76)
	gy, _, _ := procGetSystemMetrics.Call(77)
	gw, _, _ := procGetSystemMetrics.Call(78)
	gh, _, _ := procGetSystemMetrics.Call(79)
	return int(int32(gx)), int(int32(gy)), int(int32(gw)), int(int32(gh))
}
