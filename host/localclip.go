package main

import (
	"archive/zip"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"taildesk/host/internal/platform"
)

// Clipboard file của chính máy này, dùng khi máy này đang ĐIỀU KHIỂN máy khác bằng cửa sổ "Kết nối tới máy khác".
// Trình duyệt không cho trang web đặt file vào clipboard của hệ điều hành; nhưng cửa sổ đó được mở từ TailDesk đang chạy
// trên máy này, nên trang gửi các file vừa nhận từ máy kia về đây, TailDesk lưu tạm rồi đặt vào clipboard như khi bấm
// Ctrl+C trong File Explorer → người dùng Ctrl+V vào thư mục, thư, khung chat… trên máy mình.
//
//	begin  → {"b": mã đợt}
//	chunk?b=&name=   thân là một đoạn dữ liệu, nối vào cuối file
//	commit?b=        thân {"unzip": ["Thư mục.zip"]} → giải nén các thư mục (máy kia gửi thư mục ở dạng .zip), đặt clipboard
//	abort?b=

var (
	localClipMu sync.Mutex
	localClips  = map[string]string{} // mã đợt → thư mục tạm
)

func (a *App) localClipCaps(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"files": runtime.GOOS == "windows" || testMode})
}

func localClipDir(r *http.Request) (string, bool) {
	localClipMu.Lock()
	defer localClipMu.Unlock()
	d, ok := localClips[r.URL.Query().Get("b")]
	return d, ok
}

func (a *App) localClipBegin(w http.ResponseWriter, r *http.Request) {
	if ok, why := platform.FileAccess(); !ok {
		http.Error(w, why, http.StatusForbidden)
		return
	}
	root, err := stagingRoot()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	buf := make([]byte, 8)
	rand.Read(buf)
	id := hex.EncodeToString(buf)
	dir := filepath.Join(root, "nhan-"+id)
	if err := platform.AsUser(func() error { return os.MkdirAll(dir, 0o755) }); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	localClipMu.Lock()
	localClips[id] = dir
	localClipMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"b": id})
}

func (a *App) localClipChunk(w http.ResponseWriter, r *http.Request) {
	dir, ok := localClipDir(r)
	if !ok {
		http.Error(w, "đợt không tồn tại", http.StatusNotFound)
		return
	}
	rel, err := cleanRel(r.URL.Query().Get("name"))
	if err != nil || strings.ContainsRune(rel, filepath.Separator) {
		http.Error(w, "tên file không hợp lệ", http.StatusBadRequest)
		return
	}
	err = platform.AsUser(func() error {
		f, err := os.OpenFile(filepath.Join(dir, rel), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		_, err = io.Copy(f, http.MaxBytesReader(w, r.Body, 64<<20))
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		return err
	})
	if err != nil {
		http.Error(w, "không ghi được file: "+err.Error(), http.StatusInsufficientStorage)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// unzipInto giải nén một file zip vào dir (không cho đường dẫn thoát ra ngoài dir), rồi xoá file zip.
func unzipInto(zipPath, dir string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	for _, f := range zr.File {
		rel, err := cleanRel(f.Name)
		if err != nil {
			continue
		}
		dst := filepath.Join(dir, rel)
		if f.FileInfo().IsDir() {
			os.MkdirAll(dst, 0o755)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			zr.Close()
			return err
		}
		in, err := f.Open()
		if err != nil {
			continue
		}
		out, err := os.Create(dst)
		if err == nil {
			_, err = io.Copy(out, in)
			out.Close()
			os.Chtimes(dst, f.Modified, f.Modified)
		}
		in.Close()
		if err != nil {
			zr.Close()
			return err
		}
	}
	zr.Close()
	return os.Remove(zipPath)
}

func (a *App) localClipCommit(w http.ResponseWriter, r *http.Request) {
	dir, ok := localClipDir(r)
	if !ok {
		http.Error(w, "đợt không tồn tại", http.StatusNotFound)
		return
	}
	var body struct {
		Unzip []string `json:"unzip"`
	}
	json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body)
	var tops []string
	err := platform.AsUser(func() error {
		for _, name := range body.Unzip {
			rel, err := cleanRel(name)
			if err != nil || strings.ContainsRune(rel, filepath.Separator) {
				continue
			}
			if err := unzipInto(filepath.Join(dir, rel), dir); err != nil {
				return fmt.Errorf("giải nén %s: %w", name, err)
			}
		}
		ents, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, e := range ents {
			tops = append(tops, filepath.Join(dir, e.Name()))
		}
		if len(tops) == 0 {
			return errors.New("không có file nào")
		}
		return nil
	})
	if err == nil {
		err = platform.SetClipboardFiles(tops)
	}
	localClipMu.Lock()
	delete(localClips, r.URL.Query().Get("b"))
	localClipMu.Unlock()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	a.logf("Đã đặt %d mục nhận từ máy đang điều khiển vào clipboard của máy này", len(tops))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "n": len(tops)})
}

func (a *App) localClipAbort(w http.ResponseWriter, r *http.Request) {
	if dir, ok := localClipDir(r); ok {
		localClipMu.Lock()
		delete(localClips, r.URL.Query().Get("b"))
		localClipMu.Unlock()
		platform.AsUser(func() error { return os.RemoveAll(dir) })
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
