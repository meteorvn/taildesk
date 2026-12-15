//go:build !windows

// Bản giả (stub) để có thể biên dịch/kiểm thử phần logic trên Linux/macOS.
package platform

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

var errUnsupported = errors.New("chỉ hỗ trợ Windows")

func EnableDPIAwareness()        {}
func TuneSelf() string           { return "" }
func BoostChild(int) string      { return "" }
func SingleInstance(string) bool { return true }
func OtherInstance(string) bool  { return false }
func ReleaseInstance()           {}
func KillOtherInstances() int    { return 0 }
func IsSystem() bool             { return false }
func GPUInfo() (string, int) {
	if mb, _ := strconv.Atoi(os.Getenv("TAILDESK_TEST_GPU_MB")); mb > 0 {
		return "nvidia", mb
	}
	return "", 0
}
func EnableDesktopFollow() bool { return false }
func DesktopFollowing() bool    { return false }
func InputDesktop() (string, bool) {
	if testDir() != "" {
		if b, err := os.ReadFile(filepath.Join(testDir(), "desktop.txt")); err == nil {
			n := strings.TrimSpace(string(b))
			return n, n != "denied"
		}
	}
	return "Default", true
}
func RunAsSessionUser(string, ...string) error { return errUnsupported }
func RunOnDesktop(string, string, []string)    {}
func IntegrityNote() string                    { return "user" }

type DeskFollower struct{}

func (*DeskFollower) Follow() string { return "Default" }
func ListMonitors() ([]Monitor, error) {
	ms := []Monitor{{Name: "Màn hình 1", Device: `\\.\DISPLAY1`, W: 1920, H: 1080, Primary: true, Vendor: "other"}}
	fakeVD.Lock()
	defer fakeVD.Unlock()
	if fakeVD.physOff {
		ms = nil
	}
	for _, d := range fakeVD.live {
		ms = append(ms, Monitor{Index: len(ms), Name: d.Device, Device: d.Device, W: d.w, H: d.h, Vendor: "other"})
	}
	if len(ms) > 0 && fakeVD.physOff {
		ms[0].Primary = true
	}
	return ms, nil
}
func VirtualScreen() (int, int, int, int) { return 0, 0, 1920, 1080 }

type Injector struct{}

func NewInjector() *Injector       { return &Injector{} }
func (*Injector) MoveAbs(int, int) {}
func (*Injector) MoveRel(int, int) {}
func (*Injector) Button(b int, down bool) { // chạy thử: ghi lại nút chuột để kiểm tra (buttons.log)
	if testDir() != "" {
		if f, err := os.OpenFile(filepath.Join(testDir(), "buttons.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			fmt.Fprintf(f, "%d%v ", b, map[bool]string{true: "+", false: "-"}[down])
			f.Close()
		}
	}
}
func (*Injector) Wheel(int, int) {}
func (*Injector) KeyCode(code string, down bool) { // chạy thử: ghi lại phím để kiểm tra (keys.log)
	if testDir() != "" {
		if f, err := os.OpenFile(filepath.Join(testDir(), "keys.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			fmt.Fprintf(f, "%s %v\n", code, down)
			f.Close()
		}
	}
}
func (*Injector) Key(Key, bool)          {}
func (*Injector) Text(string)            {}
func (*Injector) ReleaseAll()            {}
func (*Injector) Close()                 {}
func (*Injector) Touch(TouchEvent) bool  { return false }
func (*Injector) TouchError() string     { return "chỉ hỗ trợ Windows" }
func (*Injector) Pen(PenEvent) bool      { return false }
func PenSupported() bool                 { return false }
func GetCursor() CursorState             { return CursorState{Visible: true} }
func GetCursorShape(uintptr) CursorShape { return CursorShape{CSS: "default"} }

type AudioFormat struct {
	SampleRate, Channels, Bits int
	Float                      bool
}

func (AudioFormat) FFmpegFormat() string { return "f32le" }

func CaptureLoopback(ctx context.Context, ready func(AudioFormat) (io.Writer, error)) error {
	return errUnsupported
}

type TrayItem struct {
	Label    func() string
	Disabled bool
	OnClick  func()
}

type Tray struct {
	IconPath, Tooltip string
	Items             []TrayItem
	OnOpen            func()
	quit              chan struct{}
}

func (t *Tray) Run() error {
	t.quit = make(chan struct{})
	<-t.quit
	return nil
}
func (t *Tray) Notify(string, string) {}
func (t *Tray) SetTooltip(string)     {}
func (t *Tray) Quit() {
	if t.quit != nil {
		close(t.quit)
	}
}
func MessageBox(string, string)            {}
func OpenAppWindow(string)                 {}
func OpenClientWindow(string, string) bool { return false }
func ShellOpen(string) bool                { return false }
func Elevated() bool                       { return false }

func ConfigureCmd(*exec.Cmd) {}

// DeskProc/StartOnDesktop chỉ có trên Windows (chế độ dịch vụ).
type DeskProc struct {
	Pid    int
	Stderr io.ReadCloser
}

func StartOnDesktop(string, string, []string) (*DeskProc, error) { return nil, errUnsupported }
func (*DeskProc) Wait() error                                    { return errUnsupported }
func (*DeskProc) Kill()                                          {}
func (*DeskProc) Exited() bool                                   { return true }
func AttachKillJob(int)                                          {}

// Kiểm thử: đọc "x y h" (hoặc "norect") từ caret.txt trong TAILDESK_TEST_DIR để giả lập con trỏ nhập kiểu cũ.
func GetCaret() Caret {
	if testDir() == "" {
		return Caret{}
	}
	b, err := os.ReadFile(filepath.Join(testDir(), "caret.txt"))
	if err != nil {
		return Caret{}
	}
	if strings.TrimSpace(string(b)) == "norect" {
		return Caret{Active: true, NoRect: true}
	}
	var c Caret
	if n, _ := fmt.Sscan(string(b), &c.X, &c.Y, &c.H); n < 3 {
		return Caret{}
	}
	c.Active = true
	return c
}

type XUSBReport struct {
	Buttons                   uint16
	LeftTrigger, RightTrigger uint8
	LX, LY, RX, RY            int16
}
type Gamepads struct{}

func NewGamepads() (*Gamepads, error)                                    { return nil, errUnsupported }
func (*Gamepads) Update(int, XUSBReport, func(large, small uint8)) error { return errUnsupported }
func (*Gamepads) Remove(int)                                             {}
func (*Gamepads) Close()                                                 {}

// Camera ảo / micro ảo giả lập để chạy thử: khi đặt biến TAILDESK_TEST_DIR, khung hình và âm thanh nhận
// được sẽ được đếm và ghi vào thư mục đó (camera.txt, camera.bgr, mic.txt) cho kịch bản kiểm thử đọc.
type VirtualCamera struct {
	W, H   int
	Note   string
	frames int
}

func testDir() string { return os.Getenv("TAILDESK_TEST_DIR") }

func NewVirtualCamera(w, h int, _ float32) (*VirtualCamera, error) {
	if testDir() == "" {
		return nil, errUnsupported
	}
	return &VirtualCamera{W: w, H: h}, nil
}
func (c *VirtualCamera) Send(bgr []byte) {
	if ms, _ := strconv.Atoi(os.Getenv("TAILDESK_TEST_CAM_MS")); ms > 0 {
		time.Sleep(time.Duration(ms) * time.Millisecond) // giả lập camera ảo lấy hình chậm hơn nguồn
	}
	c.frames++
	if c.frames%10 == 1 {
		os.WriteFile(filepath.Join(testDir(), "camera.bgr"), bgr, 0o600)
	}
	os.WriteFile(filepath.Join(testDir(), "camera.txt"), []byte(fmt.Sprint(c.frames)), 0o600)
}
func (*VirtualCamera) Close()        {}
func (c *VirtualCamera) InUse() bool { return c != nil && c.frames > 60 }
func VirtualCameraInstalled() bool   { return testDir() != "" }

type DefaultMic struct {
	Console string `json:"console"`
	Comm    string `json:"comm"`
}

func UseVirtualMicAsDefault() (*DefaultMic, string, error) {
	if testDir() == "" {
		return nil, "", errUnsupported
	}
	os.WriteFile(filepath.Join(testDir(), "defaultmic.txt"), []byte("CABLE Output"), 0o600)
	return &DefaultMic{Console: "mic-that", Comm: "mic-that"}, "CABLE Output (thử)", nil
}
func RestoreDefaultMic(prev *DefaultMic) error {
	if prev != nil && testDir() != "" {
		os.WriteFile(filepath.Join(testDir(), "defaultmic.txt"), []byte(prev.Console), 0o600)
	}
	return nil
}

var VirtualMicNames = []string{"CABLE Input"}

func HasVirtualMic() bool { return testDir() != "" }
func PlayToDevice(ctx context.Context, names []string, ready func(AudioFormat, string) (io.Reader, error)) error {
	if testDir() == "" {
		return errUnsupported
	}
	r, err := ready(AudioFormat{SampleRate: 48000, Channels: 2, Bits: 32, Float: true}, "CABLE Input (thử)")
	if err != nil {
		return err
	}
	buf, total := make([]byte, 19200), 0
	for ctx.Err() == nil {
		n, err := r.Read(buf)
		total += n
		os.WriteFile(filepath.Join(testDir(), "mic.txt"), []byte(fmt.Sprint(total)), 0o600)
		if err != nil {
			return err
		}
	}
	return nil
}
func SetSpeakerMute(bool) (bool, error) { return false, errUnsupported }

// Màn hình ảo giả lập (chỉ khi chạy thử với TAILDESK_TEST_DIR): đủ để kiểm tra luồng nhiều phiên / nhiều màn hình ảo.
var fakeVD struct {
	sync.Mutex
	live    map[string]*VirtualDisplay
	next    int
	physOff bool
	keep    []string
}

type VirtualDisplay struct {
	Device string
	w, h   int
}

func fakeLog(line string) {
	if testDir() == "" {
		return
	}
	f, err := os.OpenFile(filepath.Join(testDir(), "displays.txt"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err == nil {
		fmt.Fprintln(f, line)
		f.Close()
	}
}

func VirtualDisplayAvailable() bool { return testDir() != "" }
func AddVirtualDisplay(w, h, hz int, logf func(string, ...any)) (*VirtualDisplay, error) {
	if testDir() == "" {
		return nil, errUnsupported
	}
	fakeVD.Lock()
	defer fakeVD.Unlock()
	if fakeVD.live == nil {
		fakeVD.live = map[string]*VirtualDisplay{}
	}
	fakeVD.next++
	d := &VirtualDisplay{Device: fmt.Sprintf(`\\.\DISPLAY%d`, 10+fakeVD.next), w: w, h: h}
	fakeVD.live[d.Device] = d
	fakeLog(fmt.Sprintf("add %s %dx%d", d.Device, w, h))
	return d, nil
}
func (d *VirtualDisplay) Alive() bool {
	fakeVD.Lock()
	defer fakeVD.Unlock()
	return d != nil && fakeVD.live[d.Device] != nil
}
func (d *VirtualDisplay) Remove() {
	if d == nil {
		return
	}
	fakeVD.Lock()
	defer fakeVD.Unlock()
	if fakeVD.live[d.Device] != nil {
		delete(fakeVD.live, d.Device)
		fakeLog("remove " + d.Device)
	}
}

type SavedDisplay struct{ Device string }

func DisableOtherDisplays(keep ...string) []SavedDisplay {
	if testDir() == "" {
		return nil
	}
	fakeVD.Lock()
	defer fakeVD.Unlock()
	for _, k := range keep {
		if fakeVD.live[k] == nil {
			return nil
		}
	}
	fakeVD.physOff = true
	fakeLog("disable-others keep=" + strings.Join(keep, ","))
	return []SavedDisplay{{Device: `\\.\DISPLAY1`}}
}
func RestoreDisplays([]SavedDisplay) {
	fakeVD.Lock()
	fakeVD.physOff = false
	fakeVD.Unlock()
	fakeLog("restore")
}

// Ô đang nhận bàn phím: bản chạy thử đọc từ file focus.txt ("x y w h") trong TAILDESK_TEST_DIR.
func FocusSupported() bool { return testDir() != "" }
func FocusedField() FocusField {
	var f FocusField
	if b, err := os.ReadFile(filepath.Join(testDir(), "focus.txt")); err == nil && testDir() != "" {
		if n, _ := fmt.Sscan(string(b), &f.X, &f.Y, &f.W, &f.H); n == 4 {
			f.Editable = true
		}
	}
	return f
}
