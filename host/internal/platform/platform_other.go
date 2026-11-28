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
func MessageBox(string, string) {}
func OpenAppWindow(string)      {}

func ConfigureCmd(*exec.Cmd) {}
func AttachKillJob(int)      {}

func GetCaret() Caret { return Caret{} }
