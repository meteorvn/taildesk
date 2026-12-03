package main

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"taildesk/host/internal/platform"
)

// Chẩn đoán vì sao Tailscale phải đi vòng qua máy chủ trung chuyển (DERP).
//
// Tailscale tự nối thẳng hai máy khi được. Nó chỉ phải đi vòng khi NAT/tường lửa ở CẢ HAI phía đều "khó" (đổi cổng theo
// từng đích, chặn gói từ nơi lạ) và không có cổng nào được mở sẵn. Khi đó mọi cách xuyên NAT khác – kể cả WebRTC thường –
// cũng thất bại. Cách chắc chắn: mở (chuyển tiếp) một cổng UDP trên router của một trong hai phía, tốt nhất là phía máy tính
// vì nó đứng yên một chỗ. Ở đây máy host đọc `tailscale netcheck` để biết phía nó có "khó" không và nói rõ cần làm gì.

type netDiag struct {
	At        time.Time `json:"at"`
	UDP       bool      `json:"udp"`       // gửi/nhận được UDP ra Internet
	HardNAT   bool      `json:"hardNat"`   // router đổi cổng theo từng đích (MappingVariesByDestIP)
	PortMap   []string  `json:"portMap"`   // UPnP / NAT-PMP / PCP có trên router
	PublicIP  string    `json:"publicIp"`  // địa chỉ Internet công khai của máy host
	NearDERP  string    `json:"nearDerp"`  // máy chủ trung chuyển gần nhất
	LANIP     string    `json:"lanIp"`     // địa chỉ LAN của máy host (để chuyển tiếp cổng)
	Verdict   string    `json:"verdict"`   // tóm tắt
	Advice    string    `json:"advice"`    // cần làm gì
	TSVersion string    `json:"tsVersion"` // phiên bản Tailscale trên máy host
	Raw       string    `json:"-"`
}

var diagMu sync.Mutex

func optTrue(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return x == "true"
	}
	return false
}

// parseNetcheck đọc kết quả `tailscale netcheck --format=json` (hoặc dạng chữ nếu bản Tailscale cũ không có JSON).
func parseNetcheck(out []byte) (netDiag, bool) {
	var d netDiag
	var m map[string]any
	if json.Unmarshal(out, &m) == nil && m != nil {
		d.UDP = optTrue(m["UDP"])
		d.HardNAT = optTrue(m["MappingVariesByDestIP"])
		for _, k := range []string{"UPnP", "PMP", "PCP"} {
			if optTrue(m[k]) {
				d.PortMap = append(d.PortMap, map[string]string{"UPnP": "UPnP", "PMP": "NAT-PMP", "PCP": "PCP"}[k])
			}
		}
		if g, ok := m["GlobalV4"].(string); ok {
			if h, _, err := net.SplitHostPort(g); err == nil {
				d.PublicIP = h
			} else {
				d.PublicIP = g
			}
		}
		if p, ok := m["PreferredDERP"].(float64); ok && p > 0 {
			d.NearDERP = fmt.Sprint(int(p))
		}
		return d, true
	}
	// Dạng chữ: "* UDP: true", "* MappingVariesByDestIP: true", "* PortMapping: UPnP, NAT-PMP", "* IPv4: yes, 1.2.3.4:5678"
	text := string(out)
	if !strings.Contains(text, "UDP:") {
		return d, false
	}
	for _, ln := range strings.Split(text, "\n") {
		ln = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(ln), "*"))
		k, v, ok := strings.Cut(ln, ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch strings.TrimSpace(k) {
		case "UDP":
			d.UDP = v == "true"
		case "MappingVariesByDestIP":
			d.HardNAT = v == "true"
		case "PortMapping":
			for _, p := range strings.Split(v, ",") {
				if p = strings.TrimSpace(p); p != "" {
					d.PortMap = append(d.PortMap, p)
				}
			}
		case "IPv4":
			if i := strings.Index(v, ","); i >= 0 {
				if h, _, err := net.SplitHostPort(strings.TrimSpace(v[i+1:])); err == nil {
					d.PublicIP = h
				}
			}
		case "Nearest DERP":
			d.NearDERP = v
		}
	}
	return d, true
}

// tsAtLeast: phiên bản dạng "1.90.6" (có thể kèm hậu tố) có từ major.minor trở lên không.
func tsAtLeast(v string, major, minor int) bool {
	var a, b int
	if n, _ := fmt.Sscanf(strings.TrimSpace(v), "%d.%d", &a, &b); n < 2 {
		return true // không đọc được thì không kết luận
	}
	return a > major || a == major && b >= minor
}

// explain điền phần tóm tắt và lời khuyên.
func (d *netDiag) explain() {
	fwd := "chuyển tiếp (port forward) cổng UDP 41641 trên router về máy này"
	if d.LANIP != "" {
		fwd = fmt.Sprintf("chuyển tiếp (port forward) cổng UDP 41641 trên router về máy này (%s:41641)", d.LANIP)
	}
	warp := strings.HasPrefix(d.PublicIP, "104.28.") // dải địa chỉ ra Internet của Cloudflare WARP
	switch {
	case !d.UDP:
		d.Verdict = "Mạng của máy tính này chặn UDP ra Internet"
		d.Advice = "Tailscale chỉ còn cách đi vòng qua máy chủ trung chuyển. Cần cho phép UDP ra Internet trên tường lửa/router của mạng này (hoặc tắt VPN/phần mềm chặn mạng đang chạy)."
	case warp:
		d.Verdict = "Máy tính này đang ra Internet qua Cloudflare WARP"
		d.Advice = "WARP bọc mọi gói UDP trong đường hầm của Cloudflare nên Tailscale không nối thẳng được. Tắt WARP (hoặc loại trừ Tailscale khỏi WARP) rồi thử lại."
	case len(d.PortMap) > 0 && !d.HardNAT:
		d.Verdict = fmt.Sprintf("Phía máy tính thuận lợi (NAT dễ, router có %s)", strings.Join(d.PortMap, "/"))
		d.Advice = "Nếu vẫn đi vòng thì chỗ khó nằm ở mạng của thiết bị điều khiển (thường là 4G/5G hoặc mạng công ty, khách sạn). Thử đổi thiết bị sang Wi-Fi khác; nếu không được, " + fwd + " – cổng mở sẵn giúp thiết bị ở mạng khó vẫn nối thẳng được."
	case len(d.PortMap) > 0:
		d.Verdict = fmt.Sprintf("Router của máy tính đổi cổng theo từng đích (NAT khó) nhưng có %s", strings.Join(d.PortMap, "/"))
		d.Advice = "Tailscale thường vẫn nối thẳng được nhờ " + strings.Join(d.PortMap, "/") + ". Nếu vẫn đi vòng: " + fwd + "."
	case d.HardNAT:
		d.Verdict = "Router của máy tính đổi cổng theo từng đích (NAT khó) và không bật UPnP/NAT-PMP/PCP"
		d.Advice = "Đây là lý do chính Tailscale phải đi vòng. Cách sửa: bật UPnP trên router, hoặc " + fwd + "."
	default:
		d.Verdict = "Router của máy tính giữ cổng ổn định nhưng không bật UPnP/NAT-PMP/PCP"
		d.Advice = "Router có thể đang chặn gói từ nơi lạ. Cách sửa chắc chắn nhất: " + fwd + " (hoặc bật UPnP trên router)."
	}
}

func lanIPv4() string {
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && isLANIP(n.IP) && !isTailscaleIP(n.IP) && !n.IP.IsLoopback() && !n.IP.IsLinkLocalUnicast() {
			return n.IP.String()
		}
	}
	return ""
}

func (a *App) diagSnapshot() *netDiag {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.diag
}

// runNetDiag chạy `tailscale netcheck` (mất vài giây) và lưu kết quả. force = bỏ qua kết quả còn mới.
func (a *App) runNetDiag(force bool) *netDiag {
	diagMu.Lock()
	defer diagMu.Unlock()
	a.mu.Lock()
	cur := a.diag
	a.mu.Unlock()
	if cur != nil && !force && time.Since(cur.At) < 10*time.Minute {
		return cur
	}
	out, err := runTS(25*time.Second, "netcheck", "--format=json")
	if testMode {
		if b, e := os.ReadFile(filepath.Join(os.Getenv("TAILDESK_TEST_DIR"), "netcheck.json")); e == nil {
			out, err = b, nil
		}
	}
	d, ok := parseNetcheck(out)
	if !ok {
		if out2, _ := runTS(25*time.Second, "netcheck"); len(out2) > 0 {
			out = out2
			d, ok = parseNetcheck(out2)
		}
	}
	if !ok {
		if err != nil {
			a.logf("Chẩn đoán mạng: không chạy được “tailscale netcheck” (%v)", err)
		}
		return cur
	}
	d.At, d.LANIP, d.Raw = time.Now(), lanIPv4(), string(out)
	if v, _ := runTS(5*time.Second, "version"); len(v) > 0 {
		d.TSVersion = strings.TrimSpace(strings.SplitN(string(v), "\n", 2)[0])
	}
	d.explain()
	if d.TSVersion != "" && !tsAtLeast(d.TSVersion, 1, 86) {
		d.Advice += fmt.Sprintf(" Lưu ý: Tailscale trên máy này là bản %s – muốn đi qua trạm trung chuyển riêng (peer relay) phải từ 1.86 trở lên.", d.TSVersion)
	}
	a.mu.Lock()
	a.diag = &d
	a.mu.Unlock()
	pm := "không có"
	if len(d.PortMap) > 0 {
		pm = strings.Join(d.PortMap, ", ")
	}
	a.logf("Chẩn đoán mạng máy tính: Tailscale %s, UDP %v, NAT khó %v, mở cổng tự động %s, IP công khai %s → %s", d.TSVersion, d.UDP, d.HardNAT, pm, d.PublicIP, d.Verdict)
	writeDiagFile("netcheck.txt", fmt.Sprintf("%s\r\n%s\r\nGợi ý: %s\r\n\r\n%s", d.At.Format("2006-01-02 15:04:05"), d.Verdict, d.Advice, d.Raw))
	return &d
}

// ---- Nhật ký ra file: để xem lại sau khi TailDesk đã tắt, hoặc khi không mở được bảng điều khiển ----

var (
	logFileMu sync.Mutex
	logDirs   []string
)

func initLogFiles() {
	logDirs = []string{configDir()}
	if pd := os.Getenv("ProgramData"); pd != "" && platform.IsSystem() {
		logDirs = append(logDirs, filepath.Join(pd, "TailDesk"))
	}
	for _, d := range logDirs {
		os.MkdirAll(d, 0o755)
		p := filepath.Join(d, "host.log")
		if st, err := os.Stat(p); err == nil && st.Size() > 1<<20 { // giữ tối đa ~1 MB, bản trước đổi tên thành host.old.log
			os.Remove(filepath.Join(d, "host.old.log"))
			os.Rename(p, filepath.Join(d, "host.old.log"))
		}
	}
}

func appendLogFile(line string) {
	logFileMu.Lock()
	defer logFileMu.Unlock()
	for _, d := range logDirs {
		if f, err := os.OpenFile(filepath.Join(d, "host.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
			f.WriteString(time.Now().Format("2006-01-02 ") + line + "\r\n")
			f.Close()
		}
	}
}

func writeDiagFile(name, content string) {
	for _, d := range logDirs {
		os.WriteFile(filepath.Join(d, name), []byte(content), 0o644)
	}
}
