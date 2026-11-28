//go:build !windows

// Bản giả (stub) để có thể biên dịch/kiểm thử phần logic trên Linux/macOS.
package platform

import (
	"context"
	"errors"
	"io"
	"os/exec"
)

var errUnsupported = errors.New("chỉ hỗ trợ Windows")

func EnableDPIAwareness()        {}
func SingleInstance(string) bool { return true }
func ListMonitors() ([]Monitor, error) {
	return []Monitor{{Name: "Màn hình 1", W: 1920, H: 1080, Primary: true, Vendor: "other"}}, nil
}
func VirtualScreen() (int, int, int, int) { return 0, 0, 1920, 1080 }

type Injector struct{}

func NewInjector() *Injector             { return &Injector{} }
func (*Injector) MoveAbs(int, int)       {}
func (*Injector) MoveRel(int, int)       {}
func (*Injector) Button(int, bool)       {}
func (*Injector) Wheel(int, int)         {}
func (*Injector) KeyCode(string, bool)   {}
func (*Injector) Key(Key, bool)          {}
func (*Injector) Text(string)            {}
func (*Injector) ReleaseAll()            {}
func (*Injector) Close()                 {}
func (*Injector) Touch(TouchEvent) bool  { return false }
func (*Injector) TouchError() string     { return "chỉ hỗ trợ Windows" }
func (*Injector) Pen(PenEvent) bool      { return false }
func PenSupported() bool                 { return false }
func SetClipboard(string) bool           { return false }
func GetClipboard() string               { return "" }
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
func AttachKillJob(int)      {}

func GetCaret() Caret { return Caret{} }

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

type VirtualCamera struct{ W, H int }

func NewVirtualCamera(int, int, float32) (*VirtualCamera, error) { return nil, errUnsupported }
func (*VirtualCamera) Send([]byte)                               {}
func (*VirtualCamera) Close()                                    {}

var VirtualMicNames = []string{"CABLE Input"}

func HasVirtualMic() bool { return false }
func PlayToDevice(ctx context.Context, names []string, ready func(AudioFormat, string) (io.Reader, error)) error {
	return errUnsupported
}
func SetSpeakerMute(bool) (bool, error) { return false, errUnsupported }

type VirtualDisplay struct{ Device string }

func VirtualDisplayAvailable() bool { return false }
func AddVirtualDisplay(w, h, hz int, logf func(string, ...any)) (*VirtualDisplay, error) {
	return nil, errUnsupported
}
func (*VirtualDisplay) Alive() bool { return false }
func (*VirtualDisplay) Remove()     {}

type SavedDisplay struct{ Device string }

func DisableOtherDisplays(string) []SavedDisplay { return nil }
func RestoreDisplays([]SavedDisplay)             {}
