// TailDesk Web (NAS): phục vụ giao diện web và chuyển tiếp lệnh bắt tay tới các máy host.
// Luồng hình/tiếng (WebRTC) đi thẳng từ máy host tới trình duyệt, không qua NAS.
package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Host struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Address    string `json:"address"`
	Port       int    `json:"port"`
	CustomName bool   `json:"customName,omitempty"`
}

type store struct {
	mu    sync.Mutex
	path  string
	Hosts []Host `json:"hosts"`
}

func (s *store) load() {
	b, err := os.ReadFile(s.path)
	if err == nil {
		json.Unmarshal(b, s)
	}
	// Từ TailDesk 1.4.0 máy tính dùng cổng 4199 (trước là 41990): máy đã lưu với cổng mặc định cũ được chuyển theo.
	for i := range s.Hosts {
		if s.Hosts[i].Port == 41990 {
			s.Hosts[i].Port = 4199
		}
	}
}

func (s *store) save() {
	b, _ := json.MarshalIndent(s, "", "  ")
	tmp := s.path + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		os.Rename(tmp, s.path)
	}
}

func (s *store) find(id string) (Host, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, h := range s.Hosts {
		if h.ID == id {
			return h, true
		}
	}
	return Host{}, false
}

func env(k, d string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return d
}

var allowedNets []*net.IPNet

func init() {
	for _, c := range []string{"127.0.0.0/8", "::1/128", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16",
		"169.254.0.0/16", "fc00::/7", "fe80::/10", "100.64.0.0/10"} {
		_, n, _ := net.ParseCIDR(c)
		allowedNets = append(allowedNets, n)
	}
}

func clientIP(r *http.Request) net.IP {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		h = r.RemoteAddr
	}
	return net.ParseIP(h)
}

func privateIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	for _, n := range allowedNets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// Chỉ chấp nhận địa chỉ host là IP nội bộ/Tailscale hoặc tên máy (không cho NAS bị dùng để gọi ra Internet).
func validHostAddr(a string) bool {
	a = strings.TrimSpace(a)
	if a == "" || len(a) > 253 || strings.ContainsAny(a, "/?#@ ") {
		return false
	}
	if ip := net.ParseIP(strings.Trim(a, "[]")); ip != nil {
		return privateIP(ip)
	}
	return true // tên máy (LAN hoặc *.ts.net)
}

func newID() string {
	b := make([]byte, 6)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func main() {
	dataDir := env("DATA_DIR", "/data")
	webDir := env("WEB_DIR", "/app/web")
	port := env("PORT", "8080")
	password := os.Getenv("WEB_PASSWORD")
	allowPublic := env("ALLOW_PUBLIC", "0") == "1"
	os.MkdirAll(dataDir, 0o700)

	st := &store{path: filepath.Join(dataDir, "hosts.json")}
	st.load()
	// Thêm sẵn máy host từ biến môi trường: DEFAULT_HOSTS="Máy chính=192.168.1.20:4199,Laptop=100.101.102.103"
	if seeds := os.Getenv("DEFAULT_HOSTS"); seeds != "" && len(st.Hosts) == 0 {
		for _, item := range strings.Split(seeds, ",") {
			name, addr, ok := strings.Cut(strings.TrimSpace(item), "=")
			if !ok {
				addr, name = name, ""
			}
			host, p, err := net.SplitHostPort(addr)
			pn := 4199
			if err != nil {
				host = addr
			} else if v, e := net.LookupPort("tcp", p); e == nil {
				pn = v
			}
			if validHostAddr(host) {
				st.Hosts = append(st.Hosts, Host{ID: newID(), Name: name, Address: host, Port: pn, CustomName: name != ""})
			}
		}
		st.save()
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /nas/health", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	mux.HandleFunc("GET /nas/api/hosts", func(w http.ResponseWriter, r *http.Request) {
		st.mu.Lock()
		defer st.mu.Unlock()
		hs := st.Hosts
		if hs == nil {
			hs = []Host{}
		}
		writeJSON(w, 200, hs)
	})
	mux.HandleFunc("POST /nas/api/hosts", func(w http.ResponseWriter, r *http.Request) {
		var h Host
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&h) != nil {
			writeJSON(w, 400, map[string]string{"error": "Dữ liệu không hợp lệ"})
			return
		}
		h.Address = strings.TrimSpace(h.Address)
		if !validHostAddr(h.Address) {
			writeJSON(w, 400, map[string]string{"error": "Địa chỉ phải là IP mạng nội bộ, IP Tailscale (100.x.x.x) hoặc tên máy"})
			return
		}
		if h.Port <= 0 || h.Port > 65535 {
			h.Port = 4199
		}
		if len(h.Name) > 80 {
			h.Name = h.Name[:80]
		}
		st.mu.Lock()
		found := false
		for i := range st.Hosts {
			if h.ID != "" && st.Hosts[i].ID == h.ID {
				st.Hosts[i], found = h, true
			}
		}
		if !found {
			h.ID = newID()
			st.Hosts = append(st.Hosts, h)
		}
		st.save()
		st.mu.Unlock()
		writeJSON(w, 200, h)
	})
	mux.HandleFunc("DELETE /nas/api/hosts/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		st.mu.Lock()
		var keep []Host
		for _, h := range st.Hosts {
			if h.ID != id {
				keep = append(keep, h)
			}
		}
		st.Hosts = keep
		st.save()
		st.mu.Unlock()
		writeJSON(w, 200, map[string]bool{"ok": true})
	})

	// Chuyển tiếp: /proxy/{id}/api/{info|pair|session} → http://host:port/api/...
	transport := &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 4 * time.Second}).DialContext,
		ResponseHeaderTimeout: 30 * time.Second,
	}
	mux.HandleFunc("/proxy/{id}/api/{rest...}", func(w http.ResponseWriter, r *http.Request) {
		rest := r.PathValue("rest")
		if rest != "info" && rest != "pair" && rest != "session" {
			http.NotFound(w, r)
			return
		}
		h, ok := st.find(r.PathValue("id"))
		if !ok {
			writeJSON(w, 404, map[string]string{"error": "Không tìm thấy máy này trên NAS"})
			return
		}
		target := &url.URL{Scheme: "http", Host: net.JoinHostPort(h.Address, itoa(h.Port))}
		rp := &httputil.ReverseProxy{
			Transport: transport,
			Rewrite: func(pr *httputil.ProxyRequest) {
				pr.SetURL(target)
				pr.Out.URL.Path = "/api/" + rest
				pr.Out.URL.RawPath = ""
				pr.Out.Host = target.Host
				pr.Out.Header.Del("Cookie")
				pr.Out.Header.Del("Origin")
				pr.Out.Header.Set("X-TailDesk-Proxy", "1")
			},
			ModifyResponse: func(resp *http.Response) error {
				resp.Header.Del("Access-Control-Allow-Origin")
				return nil
			},
			ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
				writeJSON(w, 502, map[string]string{"error": "NAS không kết nối được tới " + h.Address + ". Máy đã bật và TailDesk đang chạy chưa?"})
			},
		}
		rp.ServeHTTP(w, r)
	})

	files := http.FileServer(http.Dir(webDir))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "admin") {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/" || strings.HasSuffix(r.URL.Path, ".html") || strings.HasSuffix(r.URL.Path, "sw.js") {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	})

	handler := http.Handler(mux)
	handler = guard(handler, password, allowPublic)
	log.Printf("TailDesk Web đang chạy trên cổng %s (dữ liệu: %s)", port, dataDir)
	srv := &http.Server{Addr: ":" + port, Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(srv.ListenAndServe())
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// guard: chỉ nhận truy cập từ mạng nội bộ/Tailscale; tuỳ chọn thêm mật khẩu.
func guard(next http.Handler, password string, allowPublic bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowPublic && !privateIP(clientIP(r)) {
			http.Error(w, "Chỉ truy cập được từ mạng nội bộ hoặc Tailscale", http.StatusForbidden)
			return
		}
		if password != "" && r.URL.Path != "/nas/health" {
			_, p, ok := r.BasicAuth()
			if !ok || subtle.ConstantTimeCompare([]byte(p), []byte(password)) != 1 {
				w.Header().Set("WWW-Authenticate", `Basic realm="TailDesk", charset="UTF-8"`)
				http.Error(w, "Cần mật khẩu", http.StatusUnauthorized)
				return
			}
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}
