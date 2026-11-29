package main

// Cài thành phần mở rộng ngay từ bảng điều khiển (không phải chạy lại bộ cài).
// Hiện có: micro ảo VB-CABLE – cần để dùng micro của thiết bị làm micro của máy tính.

import (
	"archive/zip"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"taildesk/host/internal/platform"
)

// Gói cài chính thức của VB-Audio (thử bản mới trước).
var vbCableURLs = []string{
	"https://download.vb-audio.com/Download_CABLE/VBCABLE_Driver_Pack45.zip",
	"https://download.vb-audio.com/Download_CABLE/VBCABLE_Driver_Pack43.zip",
}

type extraInstall struct {
	mu      sync.Mutex
	running bool
	status  string // dòng hiện trong bảng điều khiển
}

func (e *extraInstall) set(running bool, status string) {
	e.mu.Lock()
	e.running, e.status = running, status
	e.mu.Unlock()
}

func (e *extraInstall) get() (bool, string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.running, e.status
}

// installVirtualMic tải và cài VB-CABLE. Chạy nền; tiến độ đọc qua a.micInstall.
func (a *App) installVirtualMic() {
	if running, _ := a.micInstall.get(); running {
		return
	}
	if platform.HasVirtualMic() {
		a.micInstall.set(false, "Micro ảo đã được cài.")
		return
	}
	a.micInstall.set(true, "Đang tải VB-CABLE…")
	go func() {
		err := a.doInstallVirtualMic()
		switch {
		case err != nil:
			a.logf("Cài micro ảo: %v", err)
			a.micInstall.set(false, "Chưa cài được: "+err.Error())
		case platform.HasVirtualMic():
			a.logf("Đã cài micro ảo VB-CABLE")
			a.micInstall.set(false, "Đã cài xong micro ảo.")
		default:
			a.micInstall.set(false, "Bộ cài VB-CABLE đã chạy nhưng Windows chưa thấy thiết bị “CABLE Input”. Hãy khởi động lại máy tính rồi xem lại.")
		}
	}()
}

func (a *App) doInstallVirtualMic() error {
	dir, err := os.MkdirTemp("", "taildesk-vbcable-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	zipPath := filepath.Join(dir, "vbcable.zip")
	var last error
	for _, u := range vbCableURLs {
		if last = downloadFile(u, zipPath); last == nil {
			break
		}
	}
	if last != nil {
		return fmt.Errorf("không tải được VB-CABLE (%v). Có thể tải tay tại vb-audio.com/Cable rồi chạy VBCABLE_Setup_x64.exe", last)
	}
	if err := unzipTo(zipPath, dir); err != nil {
		return fmt.Errorf("gói VB-CABLE tải về bị hỏng: %v", err)
	}
	setup := filepath.Join(dir, "VBCABLE_Setup_x64.exe")
	if _, err := os.Stat(setup); err != nil {
		return fmt.Errorf("gói VB-CABLE không có VBCABLE_Setup_x64.exe")
	}
	a.micInstall.set(true, "Đang cài… Nếu Windows hỏi có cài phần mềm thiết bị của VB-Audio không, hãy bấm “Install”.")
	cmd := exec.Command(setup, "-i", "-h")
	cmd.Dir = dir
	if err := cmd.Run(); err != nil {
		if !platform.Elevated() {
			return fmt.Errorf("cần quyền quản trị để cài driver. Hãy thoát TailDesk rồi mở lại bằng “Run as administrator”, hoặc chạy lại bộ cài TailDesk và chọn mục “Micro ảo”")
		}
		// Bộ cài VB-CABLE có thể trả mã khác 0 dù đã cài xong → để bước kiểm tra thiết bị quyết định.
		a.logf("Bộ cài VB-CABLE kết thúc với: %v", err)
	}
	for i := 0; i < 20 && !platform.HasVirtualMic(); i++ { // Windows cần vài giây để hiện thiết bị mới
		time.Sleep(500 * time.Millisecond)
	}
	return nil
}

func downloadFile(url, dst string) error {
	c := &http.Client{Timeout: 3 * time.Minute}
	resp, err := c.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("máy chủ trả mã %d", resp.StatusCode)
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer f.Close()
	n, err := io.Copy(f, io.LimitReader(resp.Body, 64<<20))
	if err == nil && n < 100_000 {
		err = fmt.Errorf("file tải về quá nhỏ (%d byte)", n)
	}
	return err
}

// unzipTo giải nén vào dir; bỏ qua mọi đường dẫn tìm cách thoát ra ngoài thư mục.
func unzipTo(zipPath, dir string) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer r.Close()
	for _, f := range r.File {
		name := filepath.Clean(filepath.FromSlash(f.Name))
		if name == "." || filepath.IsAbs(name) || strings.HasPrefix(name, "..") || strings.ContainsRune(name, ':') {
			continue
		}
		dst := filepath.Join(dir, name)
		if f.FileInfo().IsDir() {
			os.MkdirAll(dst, 0o755)
			continue
		}
		os.MkdirAll(filepath.Dir(dst), 0o755)
		in, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.Create(dst)
		if err == nil {
			_, err = io.Copy(out, io.LimitReader(in, 64<<20))
			out.Close()
		}
		in.Close()
		if err != nil {
			return err
		}
	}
	return nil
}
