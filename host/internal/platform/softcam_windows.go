//go:build windows

package platform

import (
	"fmt"
	"math"
	"syscall"
	"unsafe"
)

// Camera ảo DirectShow qua thư viện softcam.dll (đăng ký khi cài đặt). Ứng dụng như Zoom, Meet trên Chrome,
// OBS, Discord thấy thiết bị "DirectShow Softcam".
var (
	softcam         = syscall.NewLazyDLL("softcam.dll")
	procScCreate    = softcam.NewProc("scCreateCamera")
	procScDelete    = softcam.NewProc("scDeleteCamera")
	procScSendFrame = softcam.NewProc("scSendFrame")
)

// VirtualCamera là camera ảo nhận ảnh BGR 24-bit.
type VirtualCamera struct {
	h    uintptr
	W, H int
}

// NewVirtualCamera tạo camera ảo kích thước w×h.
func NewVirtualCamera(w, h int, fps float32) (*VirtualCamera, error) {
	if err := softcam.Load(); err != nil {
		return nil, fmt.Errorf("thiếu camera ảo (softcam.dll) – hãy cài lại TailDesk và chọn mục camera ảo")
	}
	// Tham số float đi qua thanh ghi XMM: Go nạp cả XMM0–3 bằng giá trị 4 tham số đầu nên truyền bit pattern là đủ.
	r, _, _ := procScCreate.Call(uintptr(w), uintptr(h), uintptr(math.Float32bits(fps)))
	if r == 0 {
		return nil, fmt.Errorf("không tạo được camera ảo (có thể đang được chương trình khác dùng)")
	}
	return &VirtualCamera{h: r, W: w, H: h}, nil
}

// Send gửi một khung hình BGR24 (từ trên xuống) kích thước W×H×3.
func (c *VirtualCamera) Send(bgr []byte) {
	if c == nil || len(bgr) < c.W*c.H*3 {
		return
	}
	procScSendFrame.Call(c.h, uintptr(unsafe.Pointer(&bgr[0])))
}

// Close xoá camera ảo.
func (c *VirtualCamera) Close() {
	if c != nil && c.h != 0 {
		procScDelete.Call(c.h)
		c.h = 0
	}
}
