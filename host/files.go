package main

import (
	"archive/zip"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"

	"taildesk/host/internal/platform"
)

// Truyền file giữa thiết bị và máy tính, qua kênh dữ liệu riêng "file" (có thứ tự, không mất gói) của phiên.
//
// Tin điều khiển là JSON dạng chữ; dữ liệu file là gói nhị phân: 4 byte mã lượt truyền + nội dung.
//
//	Thiết bị → máy tính (gửi file lên):
//	  {"op":"batch","b":1,"dest":"drop|clip|dir","dir":"…"}   bắt đầu một đợt (nhiều file); máy tính trả "batchok"
//	  {"op":"put","b":1,"id":7,"name":"thư mục/a.txt","size":123}   rồi các gói nhị phân của id 7, rồi {"op":"end","id":7}
//	  {"op":"batchend","b":1}   xong đợt → máy tính lưu/đặt vào clipboard và dán; trả "done"
//	Máy tính → thiết bị (tải về):
//	  {"op":"get","id":9,"path":"C:\\…"} → "meta" {name,size(-1 nếu là thư mục nén zip)}, các gói nhị phân, rồi "end"
//	Khác: list (duyệt thư mục), url (link tải để kéo file ra ngoài), cancel, và "clipfiles" (máy tính báo vừa có file được chép).

const (
	maxClipImage = 48 << 20 // hình trong clipboard lớn hơn mức này thì không tự đồng bộ
	fileChunk    = 32 << 10
	fileBufHigh  = 4 << 20
	fileBufLow   = 1 << 20
)

type fileUpload struct {
	f     *os.File
	tmp   string
	final string
	size  int64
	got   int64
	batch *fileBatch
}

type fileBatch struct {
	id      int64
	dest    string // drop | clip | dir
	kind    string // với drop: desktop | explorer | app
	hwnd    uintptr
	dir     string            // nơi lưu
	staging bool              // lưu tạm rồi đặt vào clipboard để dán
	tops    []string          // các file/thư mục ở cấp ngoài cùng (đặt vào clipboard để dán)
	topMap  map[string]string // tên do thiết bị gửi → đường dẫn thật (sau khi tránh trùng tên)
	files   int
	failed  string
}

type fileXfer struct {
	s       *Session
	dc      *webrtc.DataChannel
	mu      sync.Mutex
	batches map[int64]*fileBatch
	ups     map[uint32]*fileUpload
	gets    map[uint32]chan struct{}
	low     chan struct{}
	closed  chan struct{}
	ownSeq  uint32        // số thứ tự clipboard do chính TailDesk đặt (không báo lại cho thiết bị)
	ownSet  []string      // danh sách file TailDesk vừa đặt vào clipboard
	imgStop chan struct{} // dừng lượt gửi hình đang dở
	imgSeq  uint32
}

func (s *Session) attachFileChannel(dc *webrtc.DataChannel) {
	x := &fileXfer{s: s, dc: dc, batches: map[int64]*fileBatch{}, ups: map[uint32]*fileUpload{}, gets: map[uint32]chan struct{}{},
		low: make(chan struct{}, 1), closed: make(chan struct{})}
	dc.SetBufferedAmountLowThreshold(fileBufLow)
	dc.OnBufferedAmountLow(func() {
		select {
		case x.low <- struct{}{}:
		default:
		}
	})
	dc.OnMessage(func(m webrtc.DataChannelMessage) {
		if m.IsString {
			x.control(m.Data)
		} else {
			x.chunk(m.Data)
		}
	})
	dc.OnOpen(func() { go x.watchClipboard() })
	dc.OnClose(func() { x.shutdown() })
	if dc.ReadyState() == webrtc.DataChannelStateOpen {
		go x.watchClipboard()
	}
	s.mu.Lock()
	s.files = x
	s.mu.Unlock()
}

func (x *fileXfer) shutdown() {
	x.mu.Lock()
	defer x.mu.Unlock()
	select {
	case <-x.closed:
		return
	default:
	}
	close(x.closed)
	for id, u := range x.ups {
		u.f.Close()
		os.Remove(u.tmp)
		delete(x.ups, id)
	}
	for id, c := range x.gets {
		close(c)
		delete(x.gets, id)
	}
}

func (x *fileXfer) reply(v map[string]any) {
	b, _ := json.Marshal(v)
	if x.dc.ReadyState() == webrtc.DataChannelStateOpen {
		x.dc.SendText(string(b))
	}
}

func (x *fileXfer) fail(id any, key string, err error) {
	x.reply(map[string]any{"op": "err", key: id, "msg": err.Error()})
}

func (x *fileXfer) control(data []byte) {
	var m struct {
		Op   string `json:"op"`
		B    int64  `json:"b"`
		ID   uint32 `json:"id"`
		RID  int64  `json:"rid"`
		Dest string `json:"dest"`
		Dir  string `json:"dir"`
		Name string `json:"name"`
		Path string `json:"path"`
		Size int64  `json:"size"`
	}
	if json.Unmarshal(data, &m) != nil {
		return
	}
	switch m.Op {
	case "batch":
		x.startBatch(m.B, m.Dest, m.Dir)
	case "put":
		x.put(m.B, m.ID, m.Name, m.Size)
	case "end":
		x.endUpload(m.ID)
	case "batchend":
		go x.finishBatch(m.B)
	case "cancel":
		x.cancel(m.ID)
	case "list":
		go x.list(m.RID, m.Path)
	case "get":
		go x.get(m.ID, m.Path)
	case "url":
		go x.makeURL(m.RID, m.Path)
	}
}

// ---------- Gửi file lên máy tính ----------

func (x *fileXfer) startBatch(id int64, dest, dir string) {
	if ok, why := platform.FileAccess(); !ok {
		x.fail(id, "b", errors.New(why))
		return
	}
	b := &fileBatch{id: id, dest: dest, topMap: map[string]string{}}
	switch dest {
	case "dir":
		if !filepath.IsAbs(dir) {
			x.fail(id, "b", errors.New("thư mục không hợp lệ"))
			return
		}
		b.dir = dir
	case "drop":
		b.kind, b.hwnd = platform.DropTarget()
		if b.kind == "desktop" {
			b.dir = platform.DesktopFolder()
		}
		if b.dir == "" {
			b.staging = true
		}
	case "clip", "img": // img: một hình (PNG) chép từ clipboard của thiết bị → đặt vào clipboard máy tính dạng hình rồi dán
		b.staging = true
	default:
		x.fail(id, "b", errors.New("không rõ nơi lưu"))
		return
	}
	if b.staging {
		root, err := stagingRoot()
		if err != nil {
			x.fail(id, "b", err)
			return
		}
		b.dir = filepath.Join(root, fmt.Sprintf("%s-%d", time.Now().Format("150405"), id))
	}
	if err := platform.AsUser(func() error { return os.MkdirAll(b.dir, 0o755) }); err != nil {
		x.fail(id, "b", fmt.Errorf("không tạo được thư mục: %w", err))
		return
	}
	x.mu.Lock()
	x.batches[id] = b
	x.mu.Unlock()
	x.reply(map[string]any{"op": "batchok", "b": id, "target": b.kind, "dir": b.dir})
}

// cleanRel làm sạch đường dẫn tương đối do thiết bị gửi (không cho thoát ra ngoài thư mục đích).
func cleanRel(name string) (string, error) {
	name = strings.ReplaceAll(name, "\\", "/")
	var parts []string
	for _, p := range strings.Split(name, "/") {
		p = strings.TrimSpace(p)
		if p == "" || p == "." {
			continue
		}
		if p == ".." {
			return "", errors.New("tên file không hợp lệ")
		}
		p = strings.Map(func(r rune) rune {
			if r < 32 || strings.ContainsRune(`<>:"|?*`, r) {
				return '_'
			}
			return r
		}, p)
		p = strings.TrimRight(p, ". ")
		if p == "" {
			p = "_"
		}
		parts = append(parts, p)
	}
	if len(parts) == 0 {
		return "", errors.New("thiếu tên file")
	}
	return filepath.Join(parts...), nil
}

// uniquePath thêm " (2)", " (3)"… nếu đã có file cùng tên.
func uniquePath(p string) string {
	if _, err := os.Lstat(p); err != nil {
		return p
	}
	ext := filepath.Ext(p)
	base := strings.TrimSuffix(p, ext)
	for i := 2; i < 10000; i++ {
		q := fmt.Sprintf("%s (%d)%s", base, i, ext)
		if _, err := os.Lstat(q); err != nil {
			return q
		}
	}
	return p
}

func (x *fileXfer) put(bid int64, id uint32, name string, size int64) {
	x.mu.Lock()
	b := x.batches[bid]
	x.mu.Unlock()
	if b == nil {
		x.fail(id, "id", errors.New("đợt gửi không tồn tại"))
		return
	}
	if b.dest == "img" && (size > maxClipImage || b.files >= 1) {
		x.fail(id, "id", errors.New("hình quá lớn"))
		return
	}
	rel, err := cleanRel(name)
	if err != nil {
		x.fail(id, "id", err)
		return
	}
	parts := strings.SplitN(rel, string(filepath.Separator), 2)
	top, rest := parts[0], ""
	if len(parts) == 2 {
		rest = parts[1]
	}
	u := &fileUpload{size: size, batch: b}
	err = platform.AsUser(func() error {
		// File/thư mục ở cấp ngoài cùng trùng tên với thứ đã có → đổi tên cả nhánh thành "tên (2)" (giống Explorer).
		x.mu.Lock()
		real, seen := b.topMap[top]
		if !seen || rest == "" {
			real = uniquePath(filepath.Join(b.dir, top))
			for _, t := range b.tops { // hai file cùng tên trong một đợt
				if strings.EqualFold(t, real) {
					real = uniquePath(real + "_")
				}
			}
			b.topMap[top] = real
			b.tops = append(b.tops, real)
		}
		x.mu.Unlock()
		u.final = filepath.Join(real, rest)
		if err := os.MkdirAll(filepath.Dir(u.final), 0o755); err != nil {
			return err
		}
		u.tmp = u.final + ".taildesk-part"
		f, err := os.Create(u.tmp)
		u.f = f
		return err
	})
	if err != nil {
		x.fail(id, "id", fmt.Errorf("không ghi được %s: %w", name, err))
		return
	}
	x.mu.Lock()
	x.ups[id] = u
	b.files++
	x.mu.Unlock()
}

func (x *fileXfer) chunk(d []byte) {
	if len(d) < 4 {
		return
	}
	id := binary.BigEndian.Uint32(d)
	x.mu.Lock()
	u := x.ups[id]
	x.mu.Unlock()
	if u == nil {
		return
	}
	if _, err := u.f.Write(d[4:]); err != nil {
		x.abortUpload(id, u, fmt.Errorf("ghi file lỗi (ổ đầy?): %w", err))
		return
	}
	u.got += int64(len(d) - 4)
}

func (x *fileXfer) abortUpload(id uint32, u *fileUpload, err error) {
	x.mu.Lock()
	delete(x.ups, id)
	if u.batch != nil && u.batch.failed == "" {
		u.batch.failed = err.Error()
	}
	x.mu.Unlock()
	u.f.Close()
	os.Remove(u.tmp)
	x.fail(id, "id", err)
}

func (x *fileXfer) endUpload(id uint32) {
	x.mu.Lock()
	u := x.ups[id]
	delete(x.ups, id)
	x.mu.Unlock()
	if u == nil {
		return
	}
	err := u.f.Close()
	if err == nil && u.size >= 0 && u.got != u.size {
		err = fmt.Errorf("thiếu dữ liệu (%d/%d byte)", u.got, u.size)
	}
	if err == nil {
		err = platform.AsUser(func() error { return os.Rename(u.tmp, u.final) })
	}
	if err != nil {
		os.Remove(u.tmp)
		x.mu.Lock()
		if u.batch.failed == "" {
			u.batch.failed = err.Error()
		}
		x.mu.Unlock()
		x.fail(id, "id", err)
		return
	}
	x.reply(map[string]any{"op": "saved", "id": id})
}

func (x *fileXfer) finishBatch(bid int64) {
	x.mu.Lock()
	b := x.batches[bid]
	delete(x.batches, bid)
	x.mu.Unlock()
	if b == nil {
		return
	}
	if b.failed != "" && b.files <= 1 {
		x.reply(map[string]any{"op": "done", "b": bid, "ok": false, "msg": b.failed})
		return
	}
	msg := ""
	switch {
	case !b.staging && b.dest == "drop":
		msg = "Đã lưu vào Màn hình nền"
	case !b.staging:
		msg = "Đã lưu vào " + b.dir
	default:
		if ok, why := platform.FileAccess(); !ok {
			x.reply(map[string]any{"op": "done", "b": bid, "ok": false, "msg": why})
			return
		}
		if b.dest == "img" {
			x.finishImage(bid, b)
			return
		}
		if err := platform.SetClipboardFiles(b.tops); err != nil {
			x.reply(map[string]any{"op": "done", "b": bid, "ok": false, "msg": err.Error()})
			return
		}
		x.mu.Lock()
		x.ownSeq, x.ownSet = platform.ClipboardSeq(), b.tops
		x.mu.Unlock()
		// Dán vào đúng chỗ: thả file → đưa cửa sổ dưới chỗ thả lên trước; Ctrl+V → dán vào cửa sổ đang mở.
		if b.dest == "drop" {
			platform.FocusWindow(b.hwnd)
			time.Sleep(120 * time.Millisecond)
		}
		x.pasteKey()
		switch b.kind {
		case "explorer":
			msg = "Đã dán vào thư mục đang mở"
		default:
			msg = "Đã dán vào cửa sổ trên máy tính (file cũng nằm sẵn trong clipboard, bấm Ctrl+V để dán lại)"
		}
	}
	if b.failed != "" {
		msg += " – có file lỗi: " + b.failed
	}
	x.s.app.logf("Phiên %s: nhận %d file (%s)", x.s.ID, b.files, b.dest)
	x.reply(map[string]any{"op": "done", "b": bid, "ok": true, "msg": msg, "n": b.files})
}

// finishImage: hình chép từ thiết bị đã nhận xong → đặt vào clipboard của máy tính dưới dạng HÌNH (không phải file) để dán
// được vào Paint, Word, Photoshop, khung chat… rồi bấm Ctrl+V.
func (x *fileXfer) finishImage(bid int64, b *fileBatch) {
	defer platform.AsUser(func() error { return os.RemoveAll(b.dir) })
	fail := func(msg string) { x.reply(map[string]any{"op": "done", "b": bid, "ok": false, "msg": msg}) }
	if len(b.tops) != 1 {
		fail("không nhận được hình")
		return
	}
	var data []byte
	err := platform.AsUser(func() (e error) { data, e = os.ReadFile(b.tops[0]); return })
	if err == nil {
		err = platform.SetClipboardImage(data)
	}
	if err != nil {
		fail("không đặt được hình vào clipboard: " + err.Error())
		return
	}
	x.mu.Lock()
	x.ownSeq, x.ownSet = platform.ClipboardSeq(), nil
	x.mu.Unlock()
	x.pasteKey()
	x.s.app.logf("Phiên %s: nhận 1 hình từ clipboard của thiết bị (%d KB)", x.s.ID, len(data)/1024)
	x.reply(map[string]any{"op": "done", "b": bid, "ok": true, "msg": "Đã dán hình vào máy tính", "n": 1, "quiet": true})
}

// markOwn ghi nhận lần đổi clipboard vừa rồi là do TailDesk đặt (không báo ngược lại cho thiết bị).
func (x *fileXfer) markOwn() {
	x.mu.Lock()
	x.ownSeq, x.ownSet = platform.ClipboardSeq(), nil
	x.mu.Unlock()
}

// pasteKey bấm Ctrl+V trên máy tính.
func (x *fileXfer) pasteKey() {
	x.s.inj.KeyCode("ControlLeft", false)
	x.s.inj.KeyCode("ControlRight", false)
	time.Sleep(30 * time.Millisecond)
	x.s.inj.KeyCode("ControlLeft", true)
	x.s.inj.KeyCode("KeyV", true)
	x.s.inj.KeyCode("KeyV", false)
	x.s.inj.KeyCode("ControlLeft", false)
}

// sendImage gửi hình vừa được chép trên máy tính sang thiết bị (để thiết bị đặt vào clipboard của nó).
func (x *fileXfer) sendImage(data []byte) {
	stop := make(chan struct{})
	x.mu.Lock()
	if x.imgStop != nil { // hình trước chưa gửi xong mà đã có hình mới → bỏ hình cũ
		close(x.imgStop)
	}
	x.imgStop = stop
	x.imgSeq++
	id := 0x80000000 | x.imgSeq // dải mã riêng, không trùng mã do thiết bị đặt
	x.mu.Unlock()
	defer func() {
		x.mu.Lock()
		if x.imgStop == stop {
			x.imgStop = nil
		}
		x.mu.Unlock()
	}()
	x.reply(map[string]any{"op": "clipimg", "id": id, "size": len(data)})
	buf := make([]byte, 4+fileChunk)
	binary.BigEndian.PutUint32(buf, id)
	for off := 0; off < len(data); off += fileChunk {
		n := copy(buf[4:], data[off:])
		if !x.waitBuffer(stop) {
			return
		}
		select {
		case <-stop:
			return
		default:
		}
		if x.dc.Send(buf[:4+n]) != nil {
			return
		}
	}
	x.reply(map[string]any{"op": "end", "id": id, "size": len(data)})
}

func (x *fileXfer) cancel(id uint32) {
	x.mu.Lock()
	u := x.ups[id]
	c := x.gets[id]
	delete(x.gets, id)
	x.mu.Unlock()
	if u != nil {
		x.mu.Lock()
		delete(x.ups, id)
		x.mu.Unlock()
		u.f.Close()
		os.Remove(u.tmp)
	}
	if c != nil {
		close(c)
	}
}

// stagingRoot: nơi để tạm file nhận được trước khi dán. Tự dọn file cũ hơn 1 ngày.
var stagingOnce sync.Once

func stagingRoot() (string, error) {
	dir := filepath.Join(configDir(), "transfer")
	if err := platform.AsUser(func() error { return os.MkdirAll(dir, 0o755) }); err != nil {
		return "", err
	}
	stagingOnce.Do(func() {
		go func() {
			for {
				entries, _ := os.ReadDir(dir)
				for _, e := range entries {
					if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > 24*time.Hour {
						platform.AsUser(func() error { return os.RemoveAll(filepath.Join(dir, e.Name())) })
					}
				}
				time.Sleep(time.Hour)
			}
		}()
	})
	return dir, nil
}

// ---------- Duyệt thư mục ----------

type fileEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	Dir   bool   `json:"dir"`
	Size  int64  `json:"size"`
	MTime int64  `json:"mtime"`
}

func (x *fileXfer) list(rid int64, path string) {
	if ok, why := platform.FileAccess(); !ok {
		x.fail(rid, "rid", errors.New(why))
		return
	}
	if path == "" {
		var out []fileEntry
		for _, f := range platform.UserFolders() {
			out = append(out, fileEntry{Name: f.Name, Path: f.Path, Dir: true})
		}
		x.reply(map[string]any{"op": "listing", "rid": rid, "path": "", "entries": out})
		return
	}
	var out []fileEntry
	err := platform.AsUser(func() error {
		ents, err := os.ReadDir(path)
		if err != nil {
			return err
		}
		for _, e := range ents {
			full := filepath.Join(path, e.Name())
			n := strings.ToLower(e.Name())
			if strings.HasPrefix(n, "$") || n == "desktop.ini" || n == "thumbs.db" || strings.HasSuffix(n, ".taildesk-part") || platform.IsHidden(full) {
				continue
			}
			fe := fileEntry{Name: e.Name(), Path: full, Dir: e.IsDir()}
			if info, err := e.Info(); err == nil {
				if info.Mode()&fs.ModeSymlink != 0 {
					if st, err := os.Stat(full); err == nil {
						info = st
						fe.Dir = st.IsDir()
					}
				}
				fe.MTime = info.ModTime().Unix()
				if !fe.Dir {
					fe.Size = info.Size()
				}
			}
			out = append(out, fe)
			if len(out) >= 5000 {
				break
			}
		}
		return nil
	})
	if err != nil {
		x.fail(rid, "rid", fmt.Errorf("không mở được thư mục: %w", err))
		return
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Dir != out[j].Dir {
			return out[i].Dir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	parent := filepath.Dir(path)
	if parent == path {
		parent = ""
	}
	x.reply(map[string]any{"op": "listing", "rid": rid, "path": path, "parent": parent, "entries": out})
}

// ---------- Tải file từ máy tính về ----------

// openForRead mở file hoặc thư mục (nén zip trực tiếp, không tạo file tạm) để gửi đi.
func openForRead(path string) (name string, size int64, r io.ReadCloser, err error) {
	var st os.FileInfo
	err = platform.AsUser(func() error {
		st, err = os.Stat(path)
		return err
	})
	if err != nil {
		return
	}
	name = filepath.Base(path)
	if !st.IsDir() {
		var f *os.File
		err = platform.AsUser(func() error { f, err = os.Open(path); return err })
		return name, st.Size(), f, err
	}
	pr, pw := io.Pipe()
	go func() {
		zw := zip.NewWriter(pw)
		werr := filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
			if err != nil || p == path {
				return nil
			}
			rel, _ := filepath.Rel(filepath.Dir(path), p)
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				_, err := zw.Create(rel + "/")
				return err
			}
			if !d.Type().IsRegular() {
				return nil
			}
			var f *os.File
			if platform.AsUser(func() error { var e error; f, e = os.Open(p); return e }) != nil {
				return nil // bỏ qua file không đọc được (đang bị khoá…)
			}
			defer f.Close()
			info, _ := d.Info()
			h := &zip.FileHeader{Name: rel, Method: zip.Deflate}
			if info != nil {
				h.Modified = info.ModTime()
			}
			w, err := zw.CreateHeader(h)
			if err != nil {
				return err
			}
			_, err = io.Copy(w, f)
			return err
		})
		if werr == nil {
			werr = zw.Close()
		}
		pw.CloseWithError(werr)
	}()
	return name + ".zip", -1, pr, nil
}

func (x *fileXfer) waitBuffer(stop chan struct{}) bool {
	for x.dc.BufferedAmount() > fileBufHigh {
		select {
		case <-x.low:
		case <-stop:
			return false
		case <-x.closed:
			return false
		case <-time.After(500 * time.Millisecond):
		}
	}
	return true
}

func (x *fileXfer) get(id uint32, path string) {
	if ok, why := platform.FileAccess(); !ok {
		x.fail(id, "id", errors.New(why))
		return
	}
	name, size, r, err := openForRead(path)
	if err != nil {
		x.fail(id, "id", fmt.Errorf("không mở được: %w", err))
		return
	}
	defer r.Close()
	stop := make(chan struct{})
	x.mu.Lock()
	x.gets[id] = stop
	x.mu.Unlock()
	defer func() {
		x.mu.Lock()
		if x.gets[id] == stop {
			delete(x.gets, id)
		}
		x.mu.Unlock()
	}()
	x.reply(map[string]any{"op": "meta", "id": id, "name": name, "size": size})
	buf := make([]byte, 4+fileChunk)
	binary.BigEndian.PutUint32(buf, id)
	var sent int64
	for {
		n, rerr := io.ReadFull(r, buf[4:])
		if n > 0 {
			if !x.waitBuffer(stop) {
				return
			}
			if err := x.dc.Send(buf[:4+n]); err != nil {
				return
			}
			sent += int64(n)
		}
		if rerr == io.EOF || rerr == io.ErrUnexpectedEOF {
			break
		}
		if rerr != nil {
			x.fail(id, "id", fmt.Errorf("đọc file lỗi: %w", rerr))
			return
		}
	}
	x.reply(map[string]any{"op": "end", "id": id, "size": sent})
	x.s.app.logf("Phiên %s: gửi %s (%d byte) về thiết bị", x.s.ID, name, sent)
}

// ---------- Link tải (để kéo file từ TailDesk ra màn hình của thiết bị) ----------

type dlToken struct {
	path    string
	expires time.Time
}

var (
	dlMu     sync.Mutex
	dlTokens = map[string]dlToken{}
)

func (x *fileXfer) makeURL(rid int64, path string) {
	if ok, why := platform.FileAccess(); !ok {
		x.fail(rid, "rid", errors.New(why))
		return
	}
	b := make([]byte, 16)
	rand.Read(b)
	tok := hex.EncodeToString(b)
	dlMu.Lock()
	for k, v := range dlTokens {
		if time.Now().After(v.expires) {
			delete(dlTokens, k)
		}
	}
	dlTokens[tok] = dlToken{path: path, expires: time.Now().Add(15 * time.Minute)}
	dlMu.Unlock()
	name := filepath.Base(path)
	x.reply(map[string]any{"op": "urlok", "rid": rid, "path": path, "url": "/api/dl/" + tok + "/" + url.PathEscape(name)})
}

// handleDownload phục vụ link tải tạo bởi makeURL. Link chỉ dùng được 15 phút và chỉ khi máy chưa khoá.
func (a *App) handleDownload(w http.ResponseWriter, r *http.Request) {
	dlMu.Lock()
	t, ok := dlTokens[r.PathValue("tok")]
	dlMu.Unlock()
	if !ok || time.Now().After(t.expires) {
		http.Error(w, "link đã hết hạn", http.StatusNotFound)
		return
	}
	if ok, why := platform.FileAccess(); !ok {
		http.Error(w, why, http.StatusForbidden)
		return
	}
	name, size, rd, err := openForRead(t.path)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	defer rd.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(name))
	w.Header().Set("Access-Control-Allow-Origin", "*")
	if size >= 0 {
		w.Header().Set("Content-Length", fmt.Sprint(size))
	}
	io.Copy(w, rd)
}

// ---------- Theo dõi clipboard của máy tính ----------

// watchClipboard báo cho thiết bị khi người dùng chép (Ctrl+C) file hoặc chữ trên máy tính.
func (x *fileXfer) watchClipboard() {
	last := platform.ClipboardSeq()
	t := time.NewTicker(400 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-x.closed:
			return
		case <-x.s.ctx.Done():
			return
		case <-t.C:
		}
		seq := platform.ClipboardSeq()
		if seq == last {
			continue
		}
		// Chờ chương trình vừa chép ghi xong mọi dạng dữ liệu (và các phần mềm theo dõi clipboard đọc xong) rồi mới đọc.
		time.Sleep(80 * time.Millisecond)
		seq = platform.ClipboardSeq()
		last = seq
		if ok, _ := platform.FileAccess(); !ok {
			continue
		}
		files := platform.ClipboardFiles()
		x.mu.Lock()
		own := seq == x.ownSeq || (len(files) > 0 && sameList(files, x.ownSet))
		x.mu.Unlock()
		if own {
			continue
		}
		// Báo cho thiết bị biết clipboard của máy tính vừa đổi (bất kể dạng gì – chữ có định dạng, hình, file, dữ liệu riêng
		// của ứng dụng): từ lúc này Ctrl+V phải dán đúng thứ đang có ở máy tính, không lấy clipboard của thiết bị đè lên.
		x.reply(map[string]any{"op": "clipchg"})
		if len(files) > 0 {
			var out []fileEntry
			platform.AsUser(func() error {
				for _, p := range files {
					if st, err := os.Stat(p); err == nil {
						fe := fileEntry{Name: filepath.Base(p), Path: p, Dir: st.IsDir(), MTime: st.ModTime().Unix()}
						if !fe.Dir {
							fe.Size = st.Size()
						}
						out = append(out, fe)
					}
				}
				return nil
			})
			if len(out) > 0 {
				x.reply(map[string]any{"op": "clipfiles", "files": out})
			}
			continue
		}
		txt := platform.GetClipboard()
		if txt != "" {
			if txt != x.s.lastClip.Load() {
				x.s.lastClip.Store(txt)
				x.reply(map[string]any{"op": "cliptext", "text": txt})
			}
			continue
		}
		// Không có file, không có chữ → xem có hình không (chụp màn hình, "Copy image"…). Có cả chữ lẫn hình (vd chép ô
		// Excel) thì chữ được ưu tiên như trên.
		if img := platform.ClipboardImage(); len(img) > 0 && len(img) <= maxClipImage {
			go x.sendImage(img)
		}
	}
}

func sameList(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !strings.EqualFold(a[i], b[i]) {
			return false
		}
	}
	return true
}

type clipText struct {
	mu sync.Mutex
	s  string
}

func (c *clipText) Load() string   { c.mu.Lock(); defer c.mu.Unlock(); return c.s }
func (c *clipText) Store(s string) { c.mu.Lock(); c.s = s; c.mu.Unlock() }
