//go:build windows

package platform

import (
	"fmt"
	"sync"
	"syscall"
	"unsafe"
)

// Tay cầm ảo Xbox 360 qua driver ViGEmBus (thư viện ViGEmClient.dll đặt cạnh taildesk.exe).
var (
	vigem             = syscall.NewLazyDLL("ViGEmClient.dll")
	procVigemAlloc    = vigem.NewProc("vigem_alloc")
	procVigemConnect  = vigem.NewProc("vigem_connect")
	procVigemDisc     = vigem.NewProc("vigem_disconnect")
	procVigemFree     = vigem.NewProc("vigem_free")
	procX360Alloc     = vigem.NewProc("vigem_target_x360_alloc")
	procTargetAdd     = vigem.NewProc("vigem_target_add")
	procTargetRemove  = vigem.NewProc("vigem_target_remove")
	procTargetFree    = vigem.NewProc("vigem_target_free")
	procX360Update    = vigem.NewProc("vigem_target_x360_update")
	procX360RegNotify = vigem.NewProc("vigem_target_x360_register_notification")

	rumbleOnce sync.Once
	rumbleCb   uintptr
	rumbleMu   sync.Mutex
	rumbleFns  = map[uintptr]func(large, small uint8){}
)

const vigemOK = 0x20000000

// XUSBReport là trạng thái một tay cầm Xbox 360.
type XUSBReport struct {
	Buttons      uint16
	LeftTrigger  uint8
	RightTrigger uint8
	LX, LY       int16
	RX, RY       int16
}

// Gamepads quản lý các tay cầm ảo của một phiên.
type Gamepads struct {
	mu     sync.Mutex
	client uintptr
	pads   map[int]uintptr
}

// NewGamepads kết nối tới driver ViGEmBus.
func NewGamepads() (*Gamepads, error) {
	if err := vigem.Load(); err != nil {
		return nil, fmt.Errorf("thiếu ViGEmClient.dll – hãy cài lại TailDesk")
	}
	c, _, _ := procVigemAlloc.Call()
	if c == 0 {
		return nil, fmt.Errorf("không khởi tạo được ViGEm")
	}
	if r, _, _ := procVigemConnect.Call(c); uint32(r) != vigemOK {
		procVigemFree.Call(c)
		return nil, fmt.Errorf("chưa cài driver tay cầm ViGEmBus (mã 0x%x) – chạy lại bộ cài TailDesk và chọn mục tay cầm", uint32(r))
	}
	return &Gamepads{client: c, pads: map[int]uintptr{}}, nil
}

// Update cập nhật (và tự cắm) tay cầm số idx. onRumble được gọi khi game rung tay cầm.
func (g *Gamepads) Update(idx int, r XUSBReport, onRumble func(large, small uint8)) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	t, ok := g.pads[idx]
	if !ok {
		if len(g.pads) >= 4 {
			return fmt.Errorf("tối đa 4 tay cầm")
		}
		t, _, _ = procX360Alloc.Call()
		if t == 0 {
			return fmt.Errorf("không tạo được tay cầm ảo")
		}
		if res, _, _ := procTargetAdd.Call(g.client, t); uint32(res) != vigemOK {
			procTargetFree.Call(t)
			return fmt.Errorf("không cắm được tay cầm ảo (0x%x)", uint32(res))
		}
		g.pads[idx] = t
		if onRumble != nil && procX360RegNotify.Find() == nil {
			rumbleOnce.Do(func() {
				rumbleCb = syscall.NewCallback(func(client, target, large, small, led, user uintptr) uintptr {
					rumbleMu.Lock()
					f := rumbleFns[target]
					rumbleMu.Unlock()
					if f != nil {
						f(uint8(large), uint8(small))
					}
					return 0
				})
			})
			rumbleMu.Lock()
			rumbleFns[t] = onRumble
			rumbleMu.Unlock()
			procX360RegNotify.Call(g.client, t, rumbleCb, 0)
		}
	}
	// XUSB_REPORT 12 byte: trên Windows x64 được truyền bằng con trỏ tới bản sao.
	rep := r
	procX360Update.Call(g.client, t, uintptr(unsafe.Pointer(&rep)))
	return nil
}

// Remove rút tay cầm số idx.
func (g *Gamepads) Remove(idx int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if t, ok := g.pads[idx]; ok {
		procTargetRemove.Call(g.client, t)
		procTargetFree.Call(t)
		rumbleMu.Lock()
		delete(rumbleFns, t)
		rumbleMu.Unlock()
		delete(g.pads, idx)
	}
}

// Close rút tất cả tay cầm và ngắt kết nối driver.
func (g *Gamepads) Close() {
	g.mu.Lock()
	ids := make([]int, 0, len(g.pads))
	for i := range g.pads {
		ids = append(ids, i)
	}
	g.mu.Unlock()
	for _, i := range ids {
		g.Remove(i)
	}
	procVigemDisc.Call(g.client)
	procVigemFree.Call(g.client)
}
