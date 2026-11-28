package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

var lanNets = []*net.IPNet{
	mustCIDR("10.0.0.0/8"), mustCIDR("172.16.0.0/12"), mustCIDR("192.168.0.0/16"),
	mustCIDR("169.254.0.0/16"), mustCIDR("fc00::/7"), mustCIDR("fe80::/10"),
}

func isLANIP(ip net.IP) bool {
	if testMode {
		return !ip.IsLoopback() && !isTailscaleIP(ip)
	}
	for _, n := range lanNets {
		if n.Contains(ip) && !tsULA.Contains(ip) {
			return true
		}
	}
	return false
}

func remoteIP(r *http.Request) net.IP {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	if v4 := ip.To4(); v4 != nil {
		return v4
	}
	return ip
}

// networkAllowed: chỉ nhận kết nối từ máy nội bộ (LAN) hoặc mạng Tailscale – không bao giờ từ Internet.
func networkAllowed(cfg Config, ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return true
	}
	if cfg.AllowTailscale && isTailscaleIP(ip) {
		return true
	}
	if cfg.AllowLAN && isLANIP(ip) {
		return true
	}
	return false
}

// iceIPAllowed giới hạn địa chỉ mà WebRTC được phép dùng (chỉ LAN + Tailscale).
func iceIPAllowed(cfg Config, ip net.IP) bool {
	if ip.IsLoopback() {
		return false
	}
	return (cfg.AllowTailscale && isTailscaleIP(ip)) || (cfg.AllowLAN && isLANIP(ip))
}

func hashToken(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

// Caller là người dùng đã được xác thực.
type Caller struct {
	Name     string `json:"name"`
	Via      string `json:"via"` // tailscale | pin | local
	DeviceID string `json:"deviceId,omitempty"`
	IP       string `json:"ip"`
}

// authorize xác định người gọi: bằng token đã ghép nối, hoặc bằng tài khoản Tailscale.
func (a *App) authorize(r *http.Request) (*Caller, bool) {
	cfg := a.cfg.Get()
	ip := remoteIP(r)
	if !networkAllowed(cfg, ip) {
		return nil, false
	}
	if tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "); tok != "" && tok != r.Header.Get("Authorization") {
		h := hashToken(tok)
		for _, d := range cfg.Devices {
			if subtle.ConstantTimeCompare([]byte(d.TokenHash), []byte(h)) == 1 {
				if time.Since(d.LastSeen) > 5*time.Minute { // không ghi file cấu hình ở mỗi yêu cầu
					a.cfg.Update(func(c *Config) {
						for i := range c.Devices {
							if c.Devices[i].ID == d.ID {
								c.Devices[i].LastSeen = time.Now()
							}
						}
					})
				}
				return &Caller{Name: d.Name, Via: "pin", DeviceID: d.ID, IP: ip.String()}, true
			}
		}
	}
	// Yêu cầu đi qua máy chủ web trên NAS (proxy) thì không dùng danh tính Tailscale của NAS.
	if cfg.TailscaleAuto && isTailscaleIP(ip) && r.Header.Get("X-TailDesk-Proxy") == "" {
		if id := ts.WhoIs(ip.String()); id != nil && a.loginAllowed(cfg, id.Login) {
			return &Caller{Name: id.NodeName + " (" + id.Login + ")", Via: "tailscale", IP: ip.String()}, true
		}
	}
	if ip.IsLoopback() && r.Header.Get("X-TailDesk-Proxy") == "" {
		return &Caller{Name: "Máy này", Via: "local", IP: ip.String()}, true
	}
	return nil, false
}

func (a *App) loginAllowed(cfg Config, login string) bool {
	if login == "" {
		return false
	}
	if own := ts.Status().Login; own != "" && strings.EqualFold(own, login) {
		return true
	}
	for _, l := range cfg.AllowedLogins {
		if strings.EqualFold(strings.TrimSpace(l), login) {
			return true
		}
	}
	return false
}

// ---------- Mã PIN ghép nối ----------

type pinManager struct {
	mu      sync.Mutex
	pin     string
	expires time.Time
	fails   map[string][]time.Time
}

func newPinManager() *pinManager {
	p := &pinManager{fails: map[string][]time.Time{}}
	p.rotate()
	return p
}

func (p *pinManager) rotate() {
	p.pin = randomPIN()
	p.expires = time.Now().Add(10 * time.Minute)
}

// Current trả về mã PIN hiện tại (tự đổi sau 10 phút).
func (p *pinManager) Current() (string, time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if time.Now().After(p.expires) {
		p.rotate()
	}
	return p.pin, p.expires
}

func (p *pinManager) Regenerate() {
	p.mu.Lock()
	p.rotate()
	p.mu.Unlock()
}

// Check kiểm tra PIN, chặn tạm thời một IP sau 5 lần nhập sai trong 1 phút.
func (p *pinManager) Check(ip, pin string) (ok bool, blocked bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	var recent []time.Time
	for _, t := range p.fails[ip] {
		if now.Sub(t) < time.Minute {
			recent = append(recent, t)
		}
	}
	p.fails[ip] = recent
	if len(recent) >= 5 {
		return false, true
	}
	if now.After(p.expires) {
		p.rotate()
	}
	if subtle.ConstantTimeCompare([]byte(strings.TrimSpace(pin)), []byte(p.pin)) == 1 {
		p.rotate() // mỗi mã chỉ dùng một lần
		return true, false
	}
	p.fails[ip] = append(p.fails[ip], now)
	return false, false
}
