package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strings"
	"time"

	"github.com/pion/webrtc/v4"

	"taildesk/host/internal/platform"
)

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func errJSON(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func (a *App) routes() http.Handler {
	mux := http.NewServeMux()

	// --- API công khai (LAN/Tailscale) ---
	mux.HandleFunc("GET /api/info", a.handleInfo)
	mux.HandleFunc("GET /api/dl/{tok}/{name}", a.handleDownload)
	// Clipboard của CHÍNH máy này (cửa sổ "Kết nối tới máy khác" dùng để đặt file nhận được vào clipboard) – chỉ trang mở
	// tại máy này gọi được.
	mux.HandleFunc("GET /api/admin/clip/caps", a.admin(a.localClipCaps))
	mux.HandleFunc("POST /api/admin/clip/begin", a.admin(a.localClipBegin))
	mux.HandleFunc("POST /api/admin/clip/chunk", a.admin(a.localClipChunk))
	mux.HandleFunc("POST /api/admin/clip/commit", a.admin(a.localClipCommit))
	mux.HandleFunc("POST /api/admin/clip/abort", a.admin(a.localClipAbort)) // link tải file (truyền file, kéo ra ngoài)
	mux.HandleFunc("POST /api/pair", a.handlePair)
	mux.HandleFunc("POST /api/session", a.handleSession)

	// --- API quản trị: chỉ từ chính máy host ---
	mux.HandleFunc("GET /api/admin/state", a.admin(a.handleAdminState))
	mux.HandleFunc("POST /api/admin/config", a.admin(a.handleAdminConfig))
	mux.HandleFunc("POST /api/admin/pin", a.admin(func(w http.ResponseWriter, r *http.Request) {
		a.pins.Regenerate()
		writeJSON(w, 200, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("DELETE /api/admin/devices/{id}", a.admin(func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		a.cfg.Update(func(c *Config) {
			var keep []Device
			for _, d := range c.Devices {
				if d.ID != id {
					keep = append(keep, d)
				}
			}
			c.Devices = keep
		})
		for _, s := range a.Sessions() {
			if s.Caller.DeviceID == id {
				s.Close("Thiết bị đã bị gỡ khỏi danh sách tin cậy")
			}
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("POST /api/admin/kick", a.admin(func(w http.ResponseWriter, r *http.Request) {
		for _, s := range a.Sessions() {
			s.Close("Máy host đã ngắt kết nối")
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("POST /api/admin/netcheck", a.admin(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, a.runNetDiag(true))
	}))
	mux.HandleFunc("POST /api/admin/quit", a.admin(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]bool{"ok": true})
		a.logf("Nhường chỗ cho bản TailDesk chạy quyền hệ thống (dịch vụ)")
		go func() { time.Sleep(200 * time.Millisecond); a.quit(0) }()
	}))
	mux.HandleFunc("POST /api/admin/probe", a.admin(func(w http.ResponseWriter, r *http.Request) {
		go a.ProbeEncoders(true)
		writeJSON(w, 200, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("POST /api/admin/tailscale-login", a.admin(func(w http.ResponseWriter, r *http.Request) {
		if err := ts.StartLogin(); err != nil {
			errJSON(w, 400, "Chưa cài Tailscale trên máy này")
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("POST /api/admin/install-mic", a.admin(func(w http.ResponseWriter, r *http.Request) {
		a.installVirtualMic()
		writeJSON(w, 200, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("POST /api/admin/https-check", a.admin(func(w http.ResponseWriter, r *http.Request) {
		a.tls.Recheck()
		writeJSON(w, 200, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("POST /api/admin/open-client", a.admin(func(w http.ResponseWriter, r *http.Request) {
		a.openWindow("client")
		writeJSON(w, 200, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("GET /admin", a.admin(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, filepath.Join(a.webDir, "admin.html"))
	}))

	// --- Giao diện client web ---
	files := http.FileServer(http.Dir(a.webDir))
	mux.Handle("GET /", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "admin.html") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		files.ServeHTTP(w, r)
	}))

	return a.guard(mux)
}

// guard: chặn mọi kết nối không đến từ LAN/Tailscale, thêm CORS cho client web chạy trên NAS.
func (a *App) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if e := recover(); e != nil {
				a.logf("LỖI khi xử lý %s %s: %v\n%s", r.Method, r.URL.Path, e, debug.Stack())
				http.Error(w, fmt.Sprint("Lỗi nội bộ: ", e), http.StatusInternalServerError)
			}
		}()
		if !networkAllowed(a.cfg.Get(), remoteIP(r)) {
			http.Error(w, "TailDesk chỉ nhận kết nối từ mạng nội bộ hoặc Tailscale", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Access-Control-Allow-Origin", "*")
		h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-TailDesk-Proxy")
		h.Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
		h.Set("Access-Control-Allow-Private-Network", "true")
		h.Set("X-Content-Type-Options", "nosniff")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *App) admin(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ip := remoteIP(r)
		if ip == nil || !ip.IsLoopback() || r.Header.Get("X-TailDesk-Proxy") != "" {
			http.Error(w, "Chỉ mở được trên chính máy host", http.StatusForbidden)
			return
		}
		// Chống trang web lạ gọi API quản trị qua trình duyệt (DNS rebinding / CSRF).
		if host, _, _ := net.SplitHostPort(r.Host); host != "127.0.0.1" && host != "localhost" && host != "[::1]" && host != "::1" {
			http.Error(w, "Host không hợp lệ", http.StatusForbidden)
			return
		}
		if o := r.Header.Get("Origin"); o != "" && !loopbackOrigin(o) {
			http.Error(w, "Origin không hợp lệ", http.StatusForbidden)
			return
		}
		h(w, r)
	}
}

// loopbackOrigin: trang đang gọi có phải mở từ chính máy này không (http hoặc https).
func loopbackOrigin(o string) bool {
	u, err := url.Parse(o)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	h := u.Hostname()
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

func (a *App) handleInfo(w http.ResponseWriter, r *http.Request) {
	cfg := a.cfg.Get()
	caller, ok := a.authorize(r)
	resp := map[string]any{
		"app": "taildesk", "version": Version, "id": cfg.HostID, "name": cfg.Name,
		"authorized": ok, "tailscaleAuto": cfg.TailscaleAuto,
	}
	// Máy này có HTTPS trên cùng cổng. Tên có chứng chỉ tin cậy chỉ báo cho thiết bị đã được phép
	// hoặc đang ở trong tailnet (vốn đã nhìn thấy tên đó).
	https := map[string]any{"name": ""}
	if ip := remoteIP(r); ok || (ip != nil && isTailscaleIP(ip)) {
		https["name"] = a.tls.TrustedName()
	}
	resp["https"] = https
	if ok {
		resp["caller"] = caller
		resp["codecs"] = codecsAvailable(a.Encoders())
		if ms, err := platform.ListMonitors(); err == nil {
			resp["monitors"] = ms
		}
		resp["busy"] = len(a.Sessions()) > 0
		resp["sessions"] = len(a.Sessions())
		resp["multi"] = true // cho phép nhiều thiết bị/cửa sổ cùng lúc
		resp["udpOk"] = a.udpErr == ""
		resp["pen"] = platform.PenSupported()
		resp["virtualDisplay"] = platform.VirtualDisplayAvailable()
		resp["vdMax"], _ = a.vdMax()
		resp["vdCount"] = a.vdCount()
		// Đường truyền tới thiết bị đang hỏi, và có nên thử đường trực tiếp qua Internet không (khi Tailscale phải đi vòng).
		path, relay := netPath(remoteIP(r))
		resp["net"] = map[string]any{"path": path, "relay": relay, "direct": path == "ts-relay" && !cfg.NoDirect}
		if d := a.diagSnapshot(); d != nil && path == "ts-relay" {
			resp["net"].(map[string]any)["verdict"], resp["net"].(map[string]any)["advice"] = d.Verdict, d.Advice
		}
		resp["defaults"] = map[string]any{"fps": cfg.DefaultFPS, "kbps": cfg.DefaultKbps, "mode": cfg.DefaultMode, "audio": cfg.Audio}
	}
	writeJSON(w, 200, resp)
}

func (a *App) handlePair(w http.ResponseWriter, r *http.Request) {
	var req struct{ PIN, Name string }
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req) != nil {
		errJSON(w, 400, "Yêu cầu không hợp lệ")
		return
	}
	ip := remoteIP(r).String()
	ok, blocked := a.pins.Check(ip, req.PIN)
	if blocked {
		errJSON(w, 429, "Nhập sai quá nhiều lần. Vui lòng thử lại sau 1 phút.")
		return
	}
	if !ok {
		errJSON(w, 401, "Mã ghép nối không đúng hoặc đã hết hạn")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = "Thiết bị " + ip
	}
	if len(name) > 60 {
		name = name[:60]
	}
	token := randomHex(32)
	dev := Device{ID: randomHex(6), Name: name, TokenHash: hashToken(token), Created: time.Now(), LastSeen: time.Now()}
	a.cfg.Update(func(c *Config) { c.Devices = append(c.Devices, dev) })
	a.logf("Đã ghép nối thiết bị mới: %s (%s)", name, ip)
	a.notify("TailDesk", "Đã ghép nối: "+name)
	writeJSON(w, 200, map[string]string{"token": token, "deviceId": dev.ID, "host": a.cfg.Get().Name, "hostId": a.cfg.Get().HostID})
}

// maxSessions: số phiên điều khiển tối đa cùng lúc (mỗi cửa sổ/màn hình một phiên).
const maxSessions = 4

// vdMax: số màn hình ảo tối đa nên dùng cùng lúc, tính theo card đồ hoạ của máy (mỗi màn hình ảo là thêm một luồng
// chụp + mã hoá chạy song song trên GPU). Trả về kèm lý do để báo cho người dùng.
func (a *App) vdMax() (int, string) {
	vendor, mb := platform.GPUInfo()
	hw := false
	for _, e := range a.Encoders() {
		if e.Vendor != "cpu" {
			hw = true
		}
	}
	if testMode && vendor != "" {
		hw = true
	}
	n := 2
	switch {
	case !hw:
		n = 1
	case vendor == "intel":
		n = 2
	case mb >= 7000:
		n = 4
	case mb >= 3500:
		n = 3
	case mb > 0 && mb < 1500:
		n = 1
	}
	if n > maxSessions {
		n = maxSessions
	}
	why := "không có bộ mã hoá phần cứng"
	if hw {
		why = fmt.Sprintf("card %s, %d MB bộ nhớ đồ hoạ", vendor, mb)
		if vendor == "" {
			why = "chưa đọc được thông tin card đồ hoạ"
		}
	}
	return n, why
}

// vdCount: số màn hình ảo đang được các phiên dùng.
func (a *App) vdCount() int {
	n := 0
	for _, s := range a.Sessions() {
		s.mu.Lock()
		if s.vdisplay != nil {
			n++
		}
		s.mu.Unlock()
	}
	return n
}

func (a *App) handleSession(w http.ResponseWriter, r *http.Request) {
	caller, ok := a.authorize(r)
	if !ok {
		errJSON(w, 401, "Thiết bị chưa được cho phép. Hãy ghép nối bằng mã PIN hoặc đăng nhập cùng tài khoản Tailscale.")
		return
	}
	var req struct {
		Offer    webrtc.SessionDescription `json:"offer"`
		Settings StreamSettings            `json:"settings"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req) != nil {
		errJSON(w, 400, "Yêu cầu không hợp lệ")
		return
	}
	if a.ffmpeg == "" {
		errJSON(w, 500, "Máy host thiếu FFmpeg. Hãy chạy lại bộ cài TailDesk.")
		return
	}
	if len(a.Encoders()) == 0 {
		a.ProbeEncoders(false)
	}
	// Nhiều phiên chạy song song (mỗi tab/cửa sổ client một phiên). Chỉ ngắt phiên cũ của CHÍNH tab này
	// (kết nối lại) trước khi tạo phiên mới, để màn hình ảo/tay cầm ảo của nó được gỡ xong rồi mới tạo lại.
	// Bản client cũ không gửi mã tab: chúng vẫn thay nhau như trước.
	for _, old := range a.Sessions() {
		if old.settings.Tab == req.Settings.Tab {
			old.Close("Kết nối lại từ cùng cửa sổ")
		}
	}
	if ss := a.Sessions(); len(ss) >= maxSessions {
		sort.Slice(ss, func(i, j int) bool { return ss[i].Started.Before(ss[j].Started) })
		for _, old := range ss[:len(ss)-maxSessions+1] {
			old.Close("Máy đang có quá nhiều phiên cùng lúc – ngắt phiên cũ nhất")
		}
	}
	if d := req.Settings.Display; d == "extend" || d == "only" {
		if n, why := a.vdMax(); a.vdCount() >= n {
			errJSON(w, 409, fmt.Sprintf("Máy tính này nên dùng tối đa %d màn hình ảo cùng lúc (%s). Hãy thu hồi bớt một màn hình ảo trước.", n, why))
			return
		}
	}
	sess, answer, err := a.StartSession(*caller, req.Offer, req.Settings)
	if err != nil {
		a.logf("Không tạo được phiên cho %s: %v", caller.Name, err)
		code := 500
		if errors.Is(err, errNoCodec) {
			code = 415
		}
		errJSON(w, code, err.Error())
		return
	}
	a.addSession(sess)
	a.logf("%s đã kết nối (%s, %s)", caller.Name, caller.Via, caller.IP)
	writeJSON(w, 200, map[string]any{"answer": answer, "codec": sess.settings.Codec, "session": sess.ID, "direct": sess.path == "direct"})
}

func (a *App) handleAdminState(w http.ResponseWriter, r *http.Request) {
	cfg := a.cfg.Get()
	pin, exp := a.pins.Current()
	var sess []map[string]any
	for _, s := range a.Sessions() {
		sess = append(sess, map[string]any{"id": s.ID, "caller": s.Caller, "since": s.Started, "stats": s.Stats()})
	}
	devs := make([]map[string]any, 0)
	for _, d := range cfg.Devices {
		devs = append(devs, map[string]any{"id": d.ID, "name": d.Name, "created": d.Created, "lastSeen": d.LastSeen})
	}
	mons, _ := platform.ListMonitors()
	a.mu.Lock()
	logs := append([]string(nil), a.logs...)
	probing := a.probing
	a.mu.Unlock()
	var ips []string
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, ad := range addrs {
			if n, ok := ad.(*net.IPNet); ok && (isLANIP(n.IP) && n.IP.To4() != nil) {
				ips = append(ips, n.IP.String())
			}
		}
	}
	exe, _ := os.Executable()
	writeJSON(w, 200, map[string]any{
		"version": Version, "name": cfg.Name, "pin": pin, "pinExpires": exp, "priv": platform.IntegrityNote(), "service": serviceState(), "netDiag": a.diagSnapshot(),
		"tailscale": ts.Status(), "lanIPs": ips, "port": cfg.Port, "udpPort": cfg.UDPPort,
		"sessions": sess, "devices": devs, "monitors": mons,
		"encoders": a.Encoders(), "codecs": codecsAvailable(a.Encoders()), "probing": probing,
		"ffmpeg": map[string]string{"path": a.ffmpeg, "version": a.ffver},
		"config": map[string]any{
			"name": cfg.Name, "allowLan": cfg.AllowLAN, "allowTailscale": cfg.AllowTailscale,
			"tailscaleAuto": cfg.TailscaleAuto, "allowedLogins": cfg.AllowedLogins, "tailscaleHttps": cfg.TailscaleHTTPS,
			"defaultFps": cfg.DefaultFPS, "defaultKbps": cfg.DefaultKbps, "defaultMode": cfg.DefaultMode, "audio": cfg.Audio, "direct": !cfg.NoDirect,
		},
		"pen": platform.PenSupported(), "logs": logs, "exe": exe, "https": a.tls.State(),
		"micInstall": func() map[string]any { r, st := a.micInstall.get(); return map[string]any{"running": r, "status": st} }(),
		"extras": map[string]bool{
			"camera": platform.VirtualCameraInstalled(), "mic": platform.HasVirtualMic(),
			"gamepad": mediaCaps()["gamepad"], "display": platform.VirtualDisplayAvailable(),
		},
	})
}

func (a *App) handleAdminConfig(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name           *string   `json:"name"`
		AllowLAN       *bool     `json:"allowLan"`
		AllowTailscale *bool     `json:"allowTailscale"`
		TailscaleAuto  *bool     `json:"tailscaleAuto"`
		AllowedLogins  *[]string `json:"allowedLogins"`
		TailscaleHTTPS *bool     `json:"tailscaleHttps"`
		DefaultFPS     *int      `json:"defaultFps"`
		DefaultKbps    *int      `json:"defaultKbps"`
		DefaultMode    *string   `json:"defaultMode"`
		Audio          *bool     `json:"audio"`
		Direct         *bool     `json:"direct"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req) != nil {
		errJSON(w, 400, "Dữ liệu không hợp lệ")
		return
	}
	a.cfg.Update(func(c *Config) {
		if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
			c.Name = strings.TrimSpace(*req.Name)
		}
		if req.AllowLAN != nil {
			c.AllowLAN = *req.AllowLAN
		}
		if req.Direct != nil {
			c.NoDirect = !*req.Direct
		}
		if req.AllowTailscale != nil {
			c.AllowTailscale = *req.AllowTailscale
		}
		if req.TailscaleAuto != nil {
			c.TailscaleAuto = *req.TailscaleAuto
		}
		if req.AllowedLogins != nil {
			c.AllowedLogins = nil
			for _, l := range *req.AllowedLogins {
				if l = strings.TrimSpace(l); l != "" {
					c.AllowedLogins = append(c.AllowedLogins, l)
				}
			}
		}
		if req.DefaultFPS != nil && *req.DefaultFPS > 0 {
			c.DefaultFPS = *req.DefaultFPS
		}
		if req.DefaultKbps != nil && *req.DefaultKbps >= 1000 {
			c.DefaultKbps = *req.DefaultKbps
		}
		if req.DefaultMode != nil {
			c.DefaultMode = *req.DefaultMode
		}
		if req.Audio != nil {
			c.Audio = *req.Audio
		}
		if req.TailscaleHTTPS != nil {
			c.TailscaleHTTPS = *req.TailscaleHTTPS
		}
	})
	if req.TailscaleHTTPS != nil {
		a.tls.Recheck()
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
