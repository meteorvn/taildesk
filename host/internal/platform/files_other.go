//go:build !windows

package platform

import (
	"fmt"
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
	clipImg   []byte
	imgStamp  string
	txtStamp  string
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
	clipText, clipFiles, clipImg = s, nil, nil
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
	if testDir() != "" { // file cliptext.txt giả lập việc người dùng chép chữ trên máy tính
		if b, err := os.ReadFile(filepath.Join(testDir(), "cliptext.txt")); err == nil && string(b) != txtStamp {
			clipMu.Lock()
			txtStamp, clipText, clipFiles, clipImg = string(b), string(b), nil, nil
			clipMu.Unlock()
			clipSeq.Add(1)
		}
	}
	if testDir() != "" { // file clipimage.png giả lập việc người dùng chép một hình trên máy tính
		if st, err := os.Stat(filepath.Join(testDir(), "clipimage.png")); err == nil {
			if stamp := st.ModTime().String() + fmt.Sprint(st.Size()); stamp != imgStamp {
				if b, err := os.ReadFile(filepath.Join(testDir(), "clipimage.png")); err == nil {
					clipMu.Lock()
					imgStamp, clipImg, clipFiles, clipText = stamp, b, nil, ""
					clipMu.Unlock()
					clipSeq.Add(1)
				}
			}
		}
	}
	return clipSeq.Load()
}

func ClipboardImage() []byte {
	clipMu.Lock()
	defer clipMu.Unlock()
	return clipImg
}

// SetClipboardImage: bản chạy thử vẫn chuyển PNG → DIB → PNG để kiểm tra đúng đường xử lý của Windows.
func SetClipboardImage(pngData []byte) error {
	dib, err := PNGToDIB(pngData)
	if err != nil {
		return err
	}
	back, err := DIBToPNG(dib)
	if err != nil {
		return err
	}
	clipMu.Lock()
	clipImg, clipFiles, clipText = back, nil, ""
	clipMu.Unlock()
	clipSeq.Add(1)
	if testDir() != "" {
		os.WriteFile(filepath.Join(testDir(), "clipboard-image.png"), back, 0o644)
	}
	testLog(fmt.Sprintf("image %d", len(pngData)))
	return nil
}

func SetClipboardFiles(paths []string) error {
	clipMu.Lock()
	clipFiles, clipText, clipImg = append([]string{}, paths...), "", nil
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
