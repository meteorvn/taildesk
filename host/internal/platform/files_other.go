//go:build !windows

package platform

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
)

// Bản giả của phần truyền file để chạy thử trên Linux. Khi chạy thử (TAILDESK_TEST_DIR):
//   - thư mục người dùng nằm trong <test>/home
//   - file "clipfiles.txt" giả lập việc người dùng bấm Ctrl+C trên file ở máy tính (mỗi dòng một đường dẫn)
//   - file "droptarget.txt" quyết định chỗ thả: desktop / explorer / app
//   - mọi lần đặt clipboard được ghi vào "clipboard.log"

var (
	clipMu    sync.Mutex
	clipText  string
	clipFiles []string
	clipSeq   atomic.Uint32
	clipStamp string
)

func testHome() string {
	if testDir() == "" {
		h, _ := os.UserHomeDir()
		return h
	}
	return filepath.Join(testDir(), "home")
}

func testLog(line string) {
	if testDir() == "" {
		return
	}
	f, err := os.OpenFile(filepath.Join(testDir(), "clipboard.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err == nil {
		f.WriteString(line + "\n")
		f.Close()
	}
}

func SetClipboard(s string) bool {
	clipMu.Lock()
	clipText, clipFiles = s, nil
	clipMu.Unlock()
	clipSeq.Add(1)
	testLog("text " + s)
	return true
}

func GetClipboard() string {
	clipMu.Lock()
	defer clipMu.Unlock()
	return clipText
}

func FileAccess() (bool, string) {
	if name, ok := InputDesktop(); !ok || name != "Default" {
		return false, "Máy tính đang ở màn hình khoá hoặc hộp thoại xin quyền – mở khoá rồi thử lại"
	}
	return true, ""
}

func AsUser(fn func() error) error { return fn() }

type Folder struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

func UserFolders() []Folder {
	h := testHome()
	var out []Folder
	for _, f := range []struct{ name, dir string }{{"Màn hình nền", "Desktop"}, {"Tải xuống", "Downloads"}, {"Tài liệu", "Documents"}} {
		p := filepath.Join(h, f.dir)
		if testDir() != "" {
			os.MkdirAll(p, 0o755)
		}
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			out = append(out, Folder{f.name, p})
		}
	}
	return append(out, Folder{"Thư mục cá nhân", h})
}

func DesktopFolder() string { return filepath.Join(testHome(), "Desktop") }

// ClipboardSeq: khi chạy thử, sửa file clipfiles.txt cũng làm số này tăng (giống người dùng vừa bấm Ctrl+C).
func ClipboardSeq() uint32 {
	if testDir() != "" {
		if b, err := os.ReadFile(filepath.Join(testDir(), "clipfiles.txt")); err == nil {
			clipMu.Lock()
			if string(b) != clipStamp {
				clipStamp = string(b)
				clipFiles = nil
				for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
					if l = strings.TrimSpace(l); l != "" {
						clipFiles = append(clipFiles, l)
					}
				}
				clipSeq.Add(1)
			}
			clipMu.Unlock()
		}
	}
	return clipSeq.Load()
}

func SetClipboardFiles(paths []string) error {
	clipMu.Lock()
	clipFiles, clipText = append([]string{}, paths...), ""
	clipMu.Unlock()
	clipSeq.Add(1)
	testLog("files " + strings.Join(paths, "|"))
	return nil
}

func ClipboardFiles() []string {
	clipMu.Lock()
	defer clipMu.Unlock()
	return append([]string{}, clipFiles...)
}

func DropTarget() (string, uintptr) {
	if testDir() != "" {
		if b, err := os.ReadFile(filepath.Join(testDir(), "droptarget.txt")); err == nil {
			return strings.TrimSpace(string(b)), 1
		}
	}
	return "app", 1
}

func FocusWindow(uintptr) {}

func IsHidden(path string) bool { return strings.HasPrefix(filepath.Base(path), ".") }
