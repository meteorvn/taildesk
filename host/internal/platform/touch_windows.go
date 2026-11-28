//go:build windows

package platform

import (
	"fmt"
	"time"
	"unsafe"
)

// Chạm đa điểm ảo: Windows nhận như thể máy có màn hình cảm ứng thật (tối đa 10 ngón).
// Mỗi lần gửi phải kèm TẤT CẢ các ngón đang chạm; ngón nào đứng yên cũng được gửi lại mỗi 50 ms,
// nếu không Windows coi như ngón đó đã nhấc.

type pointerTouchInfo struct {
	PointerInfo  pointerInfo
	TouchFlags   uint32
	TouchMask    uint32
	RcContact    rect
	RcContactRaw rect
	Orientation  uint32
	Pressure     uint32
}

type pointerTouchTypeInfo struct {
	Type  uint32
	_     uint32
	Touch pointerTouchInfo
}

const (
	ptTouch    = 2
	pfCanceled = 0x00008000

	touchMaskContactArea = 0x1
	touchMaskOrientation = 0x2
	touchMaskPressure    = 0x4

	maxTouches = 10
)

type touchContact struct {
	id   int // mã ngón do thiết bị gửi
	info pointerTouchTypeInfo
}

func (in *Injector) injectTouches() bool {
	if len(in.touches) == 0 {
		return true
	}
	frame := make([]pointerTouchTypeInfo, len(in.touches))
	for i := range in.touches {
		frame[i] = in.touches[i].info
	}
	r, _, e := procInjectSyntheticPointerInput.Call(in.touch, uintptr(unsafe.Pointer(&frame[0])), uintptr(len(frame)))
	if r == 0 {
		in.touchErr = fmt.Sprint(e)
	}
	in.touchAt = time.Now()
	return r != 0
}

// settleTouches bỏ các ngón vừa nhấc và chuyển các ngón còn lại sang trạng thái "đang giữ".
func (in *Injector) settleTouches() {
	keep := in.touches[:0]
	for _, c := range in.touches {
		if c.info.Touch.PointerInfo.PointerFlags&pfUp != 0 {
			continue
		}
		c.info.Touch.PointerInfo.PointerFlags = pfInRange | pfInContact | pfUpdate
		keep = append(keep, c)
	}
	in.touches = keep
}

// Touch đưa một sự kiện chạm vào Windows. Trả về false nếu Windows không nhận (xem TouchError).
func (in *Injector) Touch(e TouchEvent) bool {
	if !PenSupported() {
		in.mu.Lock()
		in.touchErr = "cần Windows 10 bản 1809 trở lên"
		in.mu.Unlock()
		return false
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	if in.closed {
		return false
	}
	if in.touch == 0 {
		h, _, err := procCreateSyntheticPointerDevice.Call(ptTouch, maxTouches, 1 /*POINTER_FEEDBACK_DEFAULT*/)
		if h == 0 {
			in.touchErr = fmt.Sprint(err)
			return false
		}
		in.touch = h
		in.startRefresh()
	}
	idx := -1
	for i := range in.touches {
		if in.touches[i].id == e.ID {
			idx = i
		}
	}
	var flags uint32
	switch e.Phase {
	case "d":
		if idx >= 0 {
			flags = pfInRange | pfInContact | pfUpdate
			break
		}
		if len(in.touches) >= maxTouches {
			return true
		}
		used := map[uint32]bool{}
		for _, c := range in.touches {
			used[c.info.Touch.PointerInfo.PointerID] = true
		}
		slot := uint32(0)
		for used[slot] {
			slot++
		}
		c := touchContact{id: e.ID}
		c.info.Type = ptTouch
		c.info.Touch.PointerInfo.PointerType = ptTouch
		c.info.Touch.PointerInfo.PointerID = slot
		in.touches = append(in.touches, c)
		idx = len(in.touches) - 1
		flags = pfInRange | pfInContact | pfDown
	case "m":
		if idx < 0 {
			return true
		}
		flags = pfInRange | pfInContact | pfUpdate
	case "u":
		if idx < 0 {
			return true
		}
		flags = pfUp
	default: // huỷ
		if idx < 0 {
			return true
		}
		flags = pfUp | pfCanceled
	}
	t := &in.touches[idx].info.Touch
	t.PointerInfo.PointerFlags = flags
	t.PointerInfo.PtPixelLocation = point{int32(e.X), int32(e.Y)}
	rx, ry := int32(clamp(e.RX, 2, 60)), int32(clamp(e.RY, 2, 60))
	t.RcContact = rect{int32(e.X) - rx, int32(e.Y) - ry, int32(e.X) + rx, int32(e.Y) + ry}
	t.Orientation = 90
	p := e.Pressure
	if p <= 0 || p > 1 {
		p = 0.5
	}
	t.Pressure = uint32(p * 1024)
	t.TouchMask = touchMaskContactArea | touchMaskOrientation | touchMaskPressure

	ok := in.injectTouches()
	if !ok && flags&pfCanceled != 0 { // một số bản Windows không nhận cờ "huỷ" → nhấc bình thường
		t.PointerInfo.PointerFlags = pfUp
		ok = in.injectTouches()
	}
	if !ok && flags&pfDown != 0 { // không đặt được ngón mới → bỏ để không kẹt
		in.touches = in.touches[:idx]
		return false
	}
	in.settleTouches()
	return ok
}

// TouchError là lỗi gần nhất khi đưa thao tác chạm vào Windows.
func (in *Injector) TouchError() string {
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.touchErr
}

// releaseTouchesLocked nhấc mọi ngón đang chạm. Phải giữ in.mu.
func (in *Injector) releaseTouchesLocked() {
	if in.touch == 0 || len(in.touches) == 0 {
		return
	}
	for i := range in.touches {
		in.touches[i].info.Touch.PointerInfo.PointerFlags = pfUp
	}
	in.injectTouches()
	in.touches = nil
}
