package main

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Đường truyền tới thiết bị. Tailscale tự nối thẳng hai máy khi được ("direct"); khi không xuyên được qua bộ định tuyến
// của hai bên, nó đi vòng qua máy chủ trung chuyển (DERP, "relay") – chậm và băng thông thấp hơn nhiều.

type tsPeers struct {
	mu   sync.Mutex
	at   time.Time
	byIP map[string]tsPeer
}

type tsPeer struct {
	CurAddr   string // địa chỉ nối thẳng đang dùng (rỗng = đang đi vòng)
	Relay     string // mã vùng máy chủ trung chuyển (DERP) của Tailscale
	PeerRelay string // trạm trung chuyển riêng (peer relay, ip:port:vni) nếu đang đi qua đó
}

var peers = &tsPeers{}

func (p *tsPeers) lookup(ip string) (tsPeer, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if time.Since(p.at) > 3*time.Second {
		p.at = time.Now()
		p.byIP = map[string]tsPeer{}
		if out, err := runTS(4*time.Second, "status", "--json"); err == nil || len(out) > 0 {
			var raw struct {
				Peer map[string]struct {
					TailscaleIPs []string
					CurAddr      string
					Relay        string
					PeerRelay    string
				}
			}
			if json.Unmarshal(out, &raw) == nil {
				for _, pr := range raw.Peer {
					for _, a := range pr.TailscaleIPs {
						p.byIP[a] = tsPeer{CurAddr: pr.CurAddr, Relay: pr.Relay, PeerRelay: pr.PeerRelay}
					}
				}
			}
		}
	}
	v, ok := p.byIP[ip]
	return v, ok
}

// netPath phân loại đường truyền tới thiết bị ở địa chỉ ip:
// "lan", "ts-direct" (Tailscale nối thẳng), "ts-peer" (qua trạm trung chuyển riêng – peer relay, vd NAS),
// "ts-relay" (qua máy chủ trung chuyển DERP của Tailscale), "ts" (Tailscale, chưa rõ).
// Trả thêm mã vùng máy chủ trung chuyển / địa chỉ trạm trung chuyển riêng nếu có.
func netPath(ip net.IP) (string, string) {
	if testMode {
		if b, err := os.ReadFile(filepath.Join(os.Getenv("TAILDESK_TEST_DIR"), "path.txt")); err == nil {
			if v := strings.TrimSpace(string(b)); v != "" {
				return v, "thử"
			}
		}
		if v := os.Getenv("TAILDESK_TEST_PATH"); v != "" {
			return v, "thử"
		}
	}
	if ip == nil || !isTailscaleIP(ip) {
		return "lan", ""
	}
	p, ok := peers.lookup(ip.String())
	switch {
	case !ok:
		return "ts", ""
	case p.CurAddr != "":
		return "ts-direct", ""
	case p.PeerRelay != "":
		h := p.PeerRelay
		if i := strings.LastIndex(h, ":"); i > 0 { // bỏ phần vni ở cuối
			h = h[:i]
		}
		return "ts-peer", h
	}
	return "ts-relay", p.Relay
}
