//go:build windows

package platform

import (
	"sync"
	"time"
	"unicode/utf16"
	"unsafe"
)

const (
	inputMouse    = 0
	inputKeyboard = 1

	mouseMove       = 0x0001
	mouseLeftDown   = 0x0002
	mouseLeftUp     = 0x0004
	mouseRightDown  = 0x0008
	mouseRightUp    = 0x0010
	mouseMiddleDown = 0x0020
	mouseMiddleUp   = 0x0040
	mouseXDown      = 0x0080
	mouseXUp        = 0x0100
	mouseWheel      = 0x0800
	mouseHWheel     = 0x1000
	mouseVirtual    = 0x4000
	mouseAbsolute   = 0x8000

	keyExtended = 0x0001
	keyUp       = 0x0002
	keyUnicode  = 0x0004
	keyScancode = 0x0008
)

// Cấu trúc INPUT trên Windows x64 có kích thước 40 byte.
type mouseInput struct {
	Type      uint32
	_         uint32
	Dx, Dy    int32
	MouseData uint32
	Flags     uint32
	Time      uint32
	_         uint32
	Extra     uintptr
}

type keybdInput struct {
	Type  uint32
	_     uint32
	Vk    uint16
	Scan  uint16
	Flags uint32
	Time  uint32
	_     uint32
	Extra uintptr
	_     [8]byte
}

const sizeofInput = 40

// Injector đưa thao tác chuột/phím/bút vào Windows và nhớ phím đang giữ để nhả khi ngắt kết nối.
type Injector struct {
	mu       sync.Mutex
	keys     map[Key]bool
	buttons  map[int]bool
	pen      uintptr
	penDown  bool            // đầu bút đang chạm
	penRange bool            // bút đang trong vùng nhận (lơ lửng hoặc chạm)
	penLast  pointerTypeInfo // trạng thái gửi gần nhất, để gửi lại khi bút đứng yên
	penAt    time.Time
	closed   bool

	touch     uintptr        // thiết bị chạm ảo
	touches   []touchContact // các ngón đang chạm
	touchAt   time.Time
	touchErr  string
	refreshOn bool
}

func NewInjector() *Injector {
	return &Injector{keys: map[Key]bool{}, buttons: map[int]bool{}}
}

func sendMouse(mi mouseInput) {
	mi.Type = inputMouse
	onInputDesktop(func() { procSendInput.Call(1, uintptr(unsafe.Pointer(&mi)), sizeofInput) })
}

func sendKeys(ki []keybdInput) {
	if len(ki) == 0 {
		return
	}
	for i := range ki {
		ki[i].Type = inputKeyboard
	}
	onInputDesktop(func() { procSendInput.Call(uintptr(len(ki)), uintptr(unsafe.Pointer(&ki[0])), sizeofInput) })
}

// MoveAbs di chuyển chuột tới toạ độ (x,y) trên toàn màn hình ảo (pixel thật).
func (in *Injector) MoveAbs(x, y int) {
	vx, vy, vw, vh := VirtualScreen()
	if vw <= 1 || vh <= 1 {
		return
	}
	nx := int32((int64(x-vx)*65535 + int64(vw-1)/2) / int64(vw-1))
	ny := int32((int64(y-vy)*65535 + int64(vh-1)/2) / int64(vh-1))
	sendMouse(mouseInput{Dx: nx, Dy: ny, Flags: mouseMove | mouseAbsolute | mouseVirtual})
}

// MoveRel di chuyển chuột tương đối (dùng cho game khoá chuột).
func (in *Injector) MoveRel(dx, dy int) {
	if dx == 0 && dy == 0 {
		return
	}
	sendMouse(mouseInput{Dx: int32(dx), Dy: int32(dy), Flags: mouseMove})
}

// Button: 0 trái, 1 giữa, 2 phải, 3 lùi, 4 tiến (giống MouseEvent.button).
func (in *Injector) Button(b int, down bool) {
	in.mu.Lock()
	if down {
		in.buttons[b] = true
	} else {
		delete(in.buttons, b)
	}
	in.mu.Unlock()
	var mi mouseInput
	switch b {
	case 0:
		mi.Flags = pick(down, mouseLeftDown, mouseLeftUp)
	case 1:
		mi.Flags = pick(down, mouseMiddleDown, mouseMiddleUp)
	case 2:
		mi.Flags = pick(down, mouseRightDown, mouseRightUp)
	case 3, 4:
		mi.Flags = pick(down, mouseXDown, mouseXUp)
		mi.MouseData = uint32(b - 2) // XBUTTON1=1, XBUTTON2=2
	default:
		return
	}
	sendMouse(mi)
}

func pick(c bool, a, b uint32) uint32 {
	if c {
		return a
	}
	return b
}

// Wheel cuộn theo đơn vị 1/120 nấc (WHEEL_DELTA = 120). dy dương = cuộn xuống như trình duyệt.
func (in *Injector) Wheel(dx, dy int) {
	if dy != 0 {
		sendMouse(mouseInput{MouseData: uint32(int32(-dy)), Flags: mouseWheel})
	}
	if dx != 0 {
		sendMouse(mouseInput{MouseData: uint32(int32(dx)), Flags: mouseHWheel})
	}
}

// KeyCode nhấn/nhả phím theo KeyboardEvent.code (dùng scan code nên chạy tốt trong game).
func (in *Injector) KeyCode(code string, down bool) {
	k, ok := KeyFromCode(code)
	if !ok {
		return
	}
	in.Key(k, down)
}

func (in *Injector) Key(k Key, down bool) {
	in.mu.Lock()
	if down {
		in.keys[k] = true
	} else {
		delete(in.keys, k)
	}
	in.mu.Unlock()
	flags := uint32(keyScancode)
	if k.Extended {
		flags |= keyExtended
	}
	if !down {
		flags |= keyUp
	}
	if k.Scan == 0x45 && !k.Extended { // Pause: chuỗi đặc biệt E1 1D 45
		if down {
			sendKeys([]keybdInput{{Vk: 0x13, Flags: 0}, {Vk: 0x13, Flags: keyUp}})
		}
		return
	}
	sendKeys([]keybdInput{{Scan: k.Scan, Flags: flags}})
}

// Text gõ chuỗi Unicode (tiếng Việt từ bàn phím ảo Android/IME).
func (in *Injector) Text(s string) {
	var ev []keybdInput
	for _, u := range utf16.Encode([]rune(s)) {
		if u == '\n' {
			sendKeys(ev)
			ev = nil
			in.Key(Key{Scan: 0x1C}, true)
			in.Key(Key{Scan: 0x1C}, false)
			continue
		}
		ev = append(ev, keybdInput{Scan: u, Flags: keyUnicode}, keybdInput{Scan: u, Flags: keyUnicode | keyUp})
	}
	sendKeys(ev)
}

// ReleaseAll nhả mọi phím/nút đang giữ (khi client mất kết nối).
func (in *Injector) ReleaseAll() {
	in.mu.Lock()
	keys := in.keys
	btns := in.buttons
	in.keys = map[Key]bool{}
	in.buttons = map[int]bool{}
	penDown := in.penDown || in.penRange
	in.releaseTouchesLocked()
	in.mu.Unlock()
	for k := range keys {
		in.Key(k, false)
	}
	for b := range btns {
		in.Button(b, false)
	}
	if penDown {
		in.Pen(PenEvent{Phase: "leave"})
	}
}

// ---------- Bút cảm ứng (Windows 10 1809+): InjectSyntheticPointerInput ----------

type pointerInfo struct {
	PointerType           uint32
	PointerID             uint32
	FrameID               uint32
	PointerFlags          uint32
	SourceDevice          uintptr
	HwndTarget            uintptr
	PtPixelLocation       point
	PtHimetricLocation    point
	PtPixelLocationRaw    point
	PtHimetricLocationRaw point
	DwTime                uint32
	HistoryCount          uint32
	InputData             int32
	DwKeyStates           uint32
	PerformanceCount      uint64
	ButtonChangeType      int32
	_                     uint32
}

type pointerPenInfo struct {
	PointerInfo pointerInfo
	PenFlags    uint32
	PenMask     uint32
	Pressure    uint32
	Rotation    uint32
	TiltX       int32
	TiltY       int32
}

type pointerTypeInfo struct {
	Type uint32
	_    uint32
	Pen  pointerPenInfo
	_    [24]byte // phần union còn lại (POINTER_TOUCH_INFO lớn hơn)
}

const (
	ptPen = 3

	pfNew          = 0x00000001
	pfInRange      = 0x00000002
	pfInContact    = 0x00000004
	pfFirstButton  = 0x00000010
	pfSecondButton = 0x00000020
	pfDown         = 0x00010000
	pfUpdate       = 0x00020000
	pfUp           = 0x00040000

	penFlagBarrel   = 0x1
	penFlagInverted = 0x2
	penFlagEraser   = 0x4

	penMaskPressure = 0x1
	penMaskRotation = 0x2
	penMaskTiltX    = 0x4
	penMaskTiltY    = 0x8

	changeFirstDown = 1
	changeFirstUp   = 2
)

// PenSupported cho biết Windows có hỗ trợ giả lập bút không.
func PenSupported() bool {
	return procCreateSyntheticPointerDevice.Find() == nil && procInjectSyntheticPointerInput.Find() == nil
}

// Pen đưa sự kiện bút (có lực nhấn, độ nghiêng, tẩy, nút bên) vào Windows Ink.
func (in *Injector) Pen(e PenEvent) bool {
	if !PenSupported() {
		return false
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	if in.closed {
		return false
	}
	if in.pen == 0 {
		h, _, _ := procCreateSyntheticPointerDevice.Call(ptPen, 1, 1 /*POINTER_FEEDBACK_DEFAULT*/)
		if h == 0 {
			return false
		}
		in.pen = h
		in.startRefresh()
	}
	var pti pointerTypeInfo
	pti.Type = ptPen
	pi := &pti.Pen.PointerInfo
	pi.PointerType = ptPen
	pi.PtPixelLocation = point{int32(e.X), int32(e.Y)}
	pti.Pen.PenMask = penMaskPressure | penMaskRotation | penMaskTiltX | penMaskTiltY
	p := e.Pressure
	if p < 0 {
		p = 0
	}
	if p > 1 {
		p = 1
	}
	pti.Pen.Pressure = uint32(p * 1024)
	pti.Pen.TiltX = int32(clamp(e.TiltX, -90, 90))
	pti.Pen.TiltY = int32(clamp(e.TiltY, -90, 90))
	pti.Pen.Rotation = uint32(clamp(e.Twist, 0, 359))
	if e.Barrel {
		pti.Pen.PenFlags |= penFlagBarrel
	}
	if e.Eraser {
		pti.Pen.PenFlags |= penFlagEraser
	}

	// Trạng thái bút theo đúng quy ước của Windows:
	// lơ lửng = INRANGE; chạm = INRANGE+INCONTACT; nhấc = UP; rời vùng nhận = không còn INRANGE.
	switch e.Phase {
	case "down":
		pi.PointerFlags = pfInRange | pfInContact | pfDown
		in.penDown, in.penRange = true, true
	case "move":
		if in.penDown {
			pi.PointerFlags = pfInRange | pfInContact | pfUpdate
		} else {
			pi.PointerFlags = pfInRange | pfUpdate
			pti.Pen.Pressure = 0
		}
		in.penRange = true
	case "up":
		pi.PointerFlags = pfUp
		pti.Pen.Pressure = 0
		in.penDown, in.penRange = false, false
	case "leave":
		if in.penDown {
			pi.PointerFlags = pfUp
			procInjectSyntheticPointerInput.Call(in.pen, uintptr(unsafe.Pointer(&pti)), 1)
		}
		pi.PointerFlags = pfUpdate
		pti.Pen.Pressure = 0
		in.penDown, in.penRange = false, false
	default: // hover
		pi.PointerFlags = pfInRange | pfUpdate
		pti.Pen.Pressure = 0
		in.penDown, in.penRange = false, true
	}
	r, _, _ := procInjectSyntheticPointerInput.Call(in.pen, uintptr(unsafe.Pointer(&pti)), 1)
	in.penLast, in.penAt = pti, time.Now()
	return r != 0
}

// startRefresh bật luồng gửi lại trạng thái bút/ngón tay (một lần). Phải giữ in.mu.
func (in *Injector) startRefresh() {
	if !in.refreshOn {
		in.refreshOn = true
		go in.refresh()
	}
}

// refresh gửi lại trạng thái bút và các ngón tay mỗi 50 ms khi chúng đứng yên. Trình duyệt không gửi sự kiện
// khi không có chuyển động, còn Windows coi bút/ngón tay đã rời đi nếu quá lâu không nhận được cập nhật.
func (in *Injector) refresh() {
	t := time.NewTicker(50 * time.Millisecond)
	defer t.Stop()
	for range t.C {
		in.mu.Lock()
		if in.closed {
			in.mu.Unlock()
			return
		}
		if in.penRange && time.Since(in.penAt) >= 45*time.Millisecond {
			pti := in.penLast
			pti.Pen.PointerInfo.PointerFlags = pfInRange | pfUpdate
			if in.penDown {
				pti.Pen.PointerInfo.PointerFlags |= pfInContact
			}
			procInjectSyntheticPointerInput.Call(in.pen, uintptr(unsafe.Pointer(&pti)), 1)
		}
		if len(in.touches) > 0 && time.Since(in.touchAt) >= 45*time.Millisecond {
			in.injectTouches()
		}
		in.mu.Unlock()
	}
}

// Close nhả mọi thứ đang giữ và gỡ bút ảo. Gọi khi phiên kết thúc.
func (in *Injector) Close() {
	in.ReleaseAll()
	in.mu.Lock()
	defer in.mu.Unlock()
	in.closed = true
	if in.pen != 0 && procDestroySyntheticPointerDevice.Find() == nil {
		procDestroySyntheticPointerDevice.Call(in.pen)
		in.pen = 0
	}
	if in.touch != 0 && procDestroySyntheticPointerDevice.Find() == nil {
		procDestroySyntheticPointerDevice.Call(in.touch)
		in.touch = 0
	}
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// ---------- Clipboard ----------

// SetClipboard đặt văn bản vào clipboard của host.
func SetClipboard(s string) bool {
	u := utf16.Encode([]rune(s + "\x00"))
	if r, _, _ := procOpenClipboard.Call(0); r == 0 {
		return false
	}
	defer procCloseClipboard.Call()
	procEmptyClipboard.Call()
	h, _, _ := procGlobalAlloc.Call(0x0002 /*GMEM_MOVEABLE*/, uintptr(len(u)*2))
	if h == 0 {
		return false
	}
	p, _, _ := procGlobalLock.Call(h)
	if p == 0 {
		return false
	}
	dst := unsafe.Slice((*uint16)(unsafe.Pointer(p)), len(u))
	copy(dst, u)
	procGlobalUnlock.Call(h)
	r, _, _ := procSetClipboardData.Call(13 /*CF_UNICODETEXT*/, h)
	return r != 0
}

// GetClipboard đọc văn bản trong clipboard của host.
func GetClipboard() string {
	if r, _, _ := procOpenClipboard.Call(0); r == 0 {
		return ""
	}
	defer procCloseClipboard.Call()
	h, _, _ := procGetClipboardData.Call(13)
	if h == 0 {
		return ""
	}
	p, _, _ := procGlobalLock.Call(h)
	if p == 0 {
		return ""
	}
	defer procGlobalUnlock.Call(h)
	var buf []uint16
	for i := 0; i < 1<<20; i++ {
		c := *(*uint16)(unsafe.Pointer(p + uintptr(i*2)))
		if c == 0 {
			break
		}
		buf = append(buf, c)
	}
	return string(utf16.Decode(buf))
}
