//go:build windows

package platform

import (
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// Hỏi Windows (UI Automation) xem ô đang nhận bàn phím có phải ô nhập chữ không. Cách cũ (con trỏ nhập
// kiểu Win32 + hình con trỏ chuột chữ I) không thấy được ô nhập trong Chrome, Edge, ứng dụng Electron,
// và báo nhầm khi chuột chỉ đang nằm trên chữ thường.
var (
	clsidCUIAutomation = guid{0xff48dba4, 0x60ef, 0x4201, [8]byte{0xaa, 0x87, 0x54, 0x10, 0x3e, 0xef, 0x59, 0x4e}}
	iidIUIAutomation   = guid{0x30cbe57d, 0xd9d0, 0x452a, [8]byte{0xab, 0x13, 0x7a, 0xc5, 0xac, 0x48, 0x25, 0xee}}
	oleaut32           = syscall.NewLazyDLL("oleaut32.dll")
	procVariantClear   = oleaut32.NewProc("VariantClear")
)

const (
	uiaBoundingRectangle   = 30001
	uiaControlType         = 30003
	uiaIsKeyboardFocusable = 30009
	uiaIsTextPatternAvail  = 30040
	uiaValueIsReadOnly     = 30046
	uiaEdit                = 50004
	uiaCustom              = 50025
	uiaDocument            = 50030
	uiaPane                = 50033
)

var uia struct {
	once sync.Once
	req  chan chan FocusField
}

// FocusSupported: máy này hỏi được ô đang nhận bàn phím.
func FocusSupported() bool { return true }

// FocusedField trả về ô đang nhận bàn phím. Mọi lệnh COM chạy trên một luồng riêng; nếu ứng dụng đang
// dùng bị treo và không trả lời, hàm trả về rỗng sau 0,5 giây thay vì kéo treo theo.
func FocusedField() FocusField {
	uia.once.Do(func() {
		uia.req = make(chan chan FocusField)
		go uiaLoop()
	})
	ch := make(chan FocusField, 1)
	select {
	case uia.req <- ch:
	default: // luồng đang bận với lần hỏi trước
		return FocusField{}
	}
	select {
	case f := <-ch:
		return f
	case <-time.After(500 * time.Millisecond):
		return FocusField{}
	}
}

func uiaLoop() {
	runtime.LockOSThread()
	procCoInitializeEx.Call(0, 0)
	var auto uintptr
	hr, _, _ := procCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidCUIAutomation)), 0, 0x1 /*INPROC*/, uintptr(unsafe.Pointer(&iidIUIAutomation)), uintptr(unsafe.Pointer(&auto)))
	for ch := range uia.req {
		if int32(hr) < 0 || auto == 0 {
			ch <- FocusField{}
			continue
		}
		ch <- uiaQuery(auto)
	}
}

func uiaProp(el uintptr, id int, v *[24]byte) bool {
	*v = [24]byte{}
	return int32(comCall(el, 10, uintptr(id), uintptr(unsafe.Pointer(&v[0])))) >= 0 // IUIAutomationElement::GetCurrentPropertyValue
}

func uiaInt(el uintptr, id int) int {
	var v [24]byte
	if !uiaProp(el, id, &v) {
		return 0
	}
	defer procVariantClear.Call(uintptr(unsafe.Pointer(&v[0])))
	if *(*uint16)(unsafe.Pointer(&v[0])) != 3 { // VT_I4
		return 0
	}
	return int(*(*int32)(unsafe.Pointer(&v[8])))
}

func uiaBool(el uintptr, id int) bool {
	var v [24]byte
	if !uiaProp(el, id, &v) {
		return false
	}
	defer procVariantClear.Call(uintptr(unsafe.Pointer(&v[0])))
	return *(*uint16)(unsafe.Pointer(&v[0])) == 11 && *(*int16)(unsafe.Pointer(&v[8])) != 0 // VT_BOOL
}

func uiaQuery(auto uintptr) FocusField {
	var el uintptr
	if int32(comCall(auto, 8, uintptr(unsafe.Pointer(&el)))) < 0 || el == 0 { // IUIAutomation::GetFocusedElement
		return FocusField{}
	}
	defer comRelease(el)
	ct := uiaInt(el, uiaControlType)
	var f FocusField
	switch ct {
	case uiaEdit, uiaDocument: // ô nhập, vùng soạn thảo (trang web chỉ đọc có ValueIsReadOnly = true)
		f.Editable = !uiaBool(el, uiaValueIsReadOnly)
	case uiaCustom, uiaPane: // trình soạn thảo tự vẽ, cửa sổ dòng lệnh
		f.Editable = uiaBool(el, uiaIsTextPatternAvail) && uiaBool(el, uiaIsKeyboardFocusable) && !uiaBool(el, uiaValueIsReadOnly)
	}
	if !f.Editable {
		return f
	}
	var v [24]byte
	if uiaProp(el, uiaBoundingRectangle, &v) {
		if *(*uint16)(unsafe.Pointer(&v[0])) == 0x2005 { // VT_ARRAY | VT_R8: [trái, trên, rộng, cao]
			sa := *(*uintptr)(unsafe.Pointer(&v[8]))
			if sa != 0 {
				n := *(*uint32)(unsafe.Pointer(sa + 24)) // rgsabound[0].cElements
				data := *(*uintptr)(unsafe.Pointer(sa + 16))
				if n >= 4 && data != 0 {
					d := (*[4]float64)(unsafe.Pointer(data))
					f.X, f.Y, f.W, f.H = int(d[0]), int(d[1]), int(d[2]), int(d[3])
				}
			}
		}
		procVariantClear.Call(uintptr(unsafe.Pointer(&v[0])))
	}
	return f
}
