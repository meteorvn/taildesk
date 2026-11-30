//go:build windows

package platform

import (
	"fmt"
	"strings"
	"syscall"
	"unsafe"
)

var (
	advapi32Boost                  = syscall.NewLazyDLL("advapi32.dll")
	winmm                          = syscall.NewLazyDLL("winmm.dll")
	procTimeBeginPeriod            = winmm.NewProc("timeBeginPeriod")
	procSetPriorityClass           = kernel32.NewProc("SetPriorityClass")
	procGetCurrentProcess          = kernel32.NewProc("GetCurrentProcess")
	procSetProcessInformation      = kernel32.NewProc("SetProcessInformation")
	procOpenProcessToken           = advapi32Boost.NewProc("OpenProcessToken")
	procLookupPrivilegeValueW      = advapi32Boost.NewProc("LookupPrivilegeValueW")
	procAdjustTokenPrivileges      = advapi32Boost.NewProc("AdjustTokenPrivileges")
	procD3DKMTSetSchedulingClass   = gdi32.NewProc("D3DKMTSetProcessSchedulingPriorityClass")
)

const (
	gpuPriorityHigh     = 4
	gpuPriorityRealtime = 5
)

// enableBasePriorityPrivilege bật quyền tăng mức ưu tiên (tài khoản quản trị có sẵn nhưng đang tắt).
func enableBasePriorityPrivilege() {
	self, _, _ := procGetCurrentProcess.Call()
	var tok syscall.Handle
	if r, _, _ := procOpenProcessToken.Call(self, 0x28, uintptr(unsafe.Pointer(&tok))); r == 0 {
		return
	}
	defer syscall.CloseHandle(tok)
	name, _ := syscall.UTF16PtrFromString("SeIncreaseBasePriorityPrivilege")
	var luid [8]byte
	if r, _, _ := procLookupPrivilegeValueW.Call(0, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&luid[0]))); r == 0 {
		return
	}
	var tp [16]byte // TOKEN_PRIVILEGES: Count(4) + LUID(8) + Attributes(4)
	*(*uint32)(unsafe.Pointer(&tp[0])) = 1
	copy(tp[4:12], luid[:])
	*(*uint32)(unsafe.Pointer(&tp[12])) = 2 // SE_PRIVILEGE_ENABLED
	procAdjustTokenPrivileges.Call(uintptr(tok), 0, uintptr(unsafe.Pointer(&tp[0])), 0, 0, 0)
}

// setGPUPriority đặt mức ưu tiên lập lịch GPU của tiến trình (giống Sunshine/OBS): khi game chiếm GPU hết công suất,
// việc chụp và mã hoá hình của TailDesk vẫn được xếp trước nên số khung hình và độ trễ không tụt theo.
// Mức cao nhất (realtime) cần quyền quản trị; không được thì dùng mức "high".
func setGPUPriority(h uintptr) string {
	if procD3DKMTSetSchedulingClass.Find() != nil {
		return "không có D3DKMT"
	}
	for _, c := range []uintptr{gpuPriorityRealtime, gpuPriorityHigh} {
		if r, _, _ := procD3DKMTSetSchedulingClass.Call(h, c); int32(r) >= 0 {
			if c == gpuPriorityRealtime {
				return "GPU realtime"
			}
			return "GPU cao (cần chạy bằng quyền quản trị để lên mức cao nhất)"
		}
	}
	return "GPU: Windows từ chối đổi mức ưu tiên"
}

// noPowerThrottle tắt chế độ tiết kiệm điện ("Efficiency mode") cho tiến trình để không bị hạ xung giữa lúc đang stream.
func noPowerThrottle(h uintptr) {
	if procSetProcessInformation.Find() != nil {
		return
	}
	var st [12]byte // PROCESS_POWER_THROTTLING_STATE {Version=1, ControlMask=EXECUTION_SPEED(1), StateMask=0}
	*(*uint32)(unsafe.Pointer(&st[0])) = 1
	*(*uint32)(unsafe.Pointer(&st[4])) = 1
	procSetProcessInformation.Call(h, 4, uintptr(unsafe.Pointer(&st[0])), uintptr(len(st)))
}

// TuneSelf đặt ưu tiên cao cho chính TailDesk (CPU, GPU, đồng hồ hệ thống 1 ms, không bị hạ xung). Trả về tóm tắt để ghi nhật ký.
func TuneSelf() string {
	var out []string
	enableBasePriorityPrivilege()
	self, _, _ := procGetCurrentProcess.Call()
	if r, _, _ := procSetPriorityClass.Call(self, 0x80); r != 0 { // HIGH_PRIORITY_CLASS
		out = append(out, "CPU cao")
	}
	noPowerThrottle(self)
	procTimeBeginPeriod.Call(1)
	out = append(out, setGPUPriority(self), "đồng hồ 1 ms")
	return strings.Join(out, ", ")
}

// BoostChild ưu tiên GPU/CPU cho tiến trình con (FFmpeg chụp và mã hoá hình): đây mới là nơi dùng GPU nhiều nhất.
func BoostChild(pid int) string {
	h, _, _ := procOpenProcess.Call(0x0200|0x1000, 0, uintptr(pid)) // PROCESS_SET_INFORMATION | PROCESS_QUERY_LIMITED_INFORMATION
	if h == 0 {
		return fmt.Sprintf("không mở được tiến trình %d", pid)
	}
	defer procCloseHandle.Call(h)
	procSetPriorityClass.Call(h, 0x80)
	noPowerThrottle(h)
	return setGPUPriority(h)
}
