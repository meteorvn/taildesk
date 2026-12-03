package main

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"taildesk/host/internal/platform"
)

// TailscaleStatus là trạng thái Tailscale trên máy host.
type TailscaleStatus struct {
	Installed bool     `json:"installed"`
	Running   bool     `json:"running"`
	State     string   `json:"state"`
	Login     string   `json:"login"`
	DNSName   string   `json:"dnsName"`
	IPs       []string `json:"ips"`
	// Tên máy mà Tailscale cấp được chứng chỉ HTTPS (rỗng = tailnet chưa bật HTTPS Certificates).
	CertDomains []string `json:"certDomains"`
}

// PeerIdentity là danh tính Tailscale của thiết bị đang kết nối.
type PeerIdentity struct {
	Login    string `json:"login"`
	Display  string `json:"display"`
	NodeName string `json:"node"`
}

type tailscale struct {
	mu        sync.Mutex
	status    TailscaleStatus
	statusAt  time.Time
	whoisAt   map[string]time.Time
	whoisVal  map[string]*PeerIdentity
	loginBusy bool
}

var ts = &tailscale{whoisAt: map[string]time.Time{}, whoisVal: map[string]*PeerIdentity{}}

var tsCGNAT = mustCIDR("100.64.0.0/10")
var tsULA = mustCIDR("fd7a:115c:a1e0::/48")

func mustCIDR(s string) *net.IPNet {
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		panic(err)
	}
	return n
}

func isTailscaleIP(ip net.IP) bool { return tsCGNAT.Contains(ip) || tsULA.Contains(ip) }

func tailscaleExe() string {
	if p, err := exec.LookPath("tailscale"); err == nil {
		return p
	}
	if runtime.GOOS == "windows" {
		for _, base := range []string{os.Getenv("ProgramFiles"), `C:\Program Files`} {
			p := filepath.Join(base, "Tailscale", "tailscale.exe")
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	}
	return ""
}

func runTS(timeout time.Duration, args ...string) ([]byte, error) {
	exe := tailscaleExe()
	if exe == "" {
		return nil, os.ErrNotExist
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	platform.ConfigureCmd(cmd)
	return cmd.Output()
}

// runTSAll giống runTS nhưng lấy cả thông báo lỗi (stderr) để hiện cho người dùng.
func runTSAll(timeout time.Duration, args ...string) ([]byte, error) {
	exe := tailscaleExe()
	if exe == "" {
		return nil, os.ErrNotExist
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	platform.ConfigureCmd(cmd)
	return cmd.CombinedOutput()
}

// Forget bỏ trạng thái đã nhớ để lần đọc sau hỏi lại Tailscale.
func (t *tailscale) Forget() {
	t.mu.Lock()
	t.statusAt = time.Time{}
	t.mu.Unlock()
}

// Status đọc `tailscale status --json` (cache 10 giây).
func (t *tailscale) Status() TailscaleStatus {
	t.mu.Lock()
	if time.Since(t.statusAt) < 10*time.Second {
		s := t.status
		t.mu.Unlock()
		return s
	}
	t.mu.Unlock()

	st := TailscaleStatus{Installed: tailscaleExe() != ""}
	if out, err := runTS(5*time.Second, "status", "--json"); err == nil || len(out) > 0 {
		var raw struct {
			BackendState string
			Self         struct {
				UserID       int64
				DNSName      string
				TailscaleIPs []string
			}
			User        map[string]struct{ LoginName string }
			CertDomains []string
		}
		if json.Unmarshal(out, &raw) == nil {
			st.State = raw.BackendState
			st.Running = raw.BackendState == "Running"
			st.DNSName = strings.TrimSuffix(raw.Self.DNSName, ".")
			st.IPs = raw.Self.TailscaleIPs
			for _, d := range raw.CertDomains {
				if d = strings.TrimSuffix(d, "."); d != "" {
					st.CertDomains = append(st.CertDomains, d)
				}
			}
			for id, u := range raw.User {
				if id == jsonID(raw.Self.UserID) {
					st.Login = u.LoginName
				}
			}
		}
	}
	t.mu.Lock()
	t.status, t.statusAt = st, time.Now()
	t.mu.Unlock()
	return st
}

func jsonID(n int64) string { b, _ := json.Marshal(n); return string(b) }

// WhoIs trả về tài khoản Tailscale của một IP trong tailnet (cache 2 phút).
func (t *tailscale) WhoIs(ip string) *PeerIdentity {
	t.mu.Lock()
	if at, ok := t.whoisAt[ip]; ok && time.Since(at) < 2*time.Minute {
		v := t.whoisVal[ip]
		t.mu.Unlock()
		return v
	}
	t.mu.Unlock()
	var id *PeerIdentity
	if out, err := runTS(4*time.Second, "whois", "--json", ip); err == nil {
		var raw struct {
			Node        struct{ Name, ComputedName string }
			UserProfile struct{ LoginName, DisplayName string }
		}
		if json.Unmarshal(out, &raw) == nil && raw.UserProfile.LoginName != "" {
			name := raw.Node.ComputedName
			if name == "" {
				name = strings.Split(raw.Node.Name, ".")[0]
			}
			id = &PeerIdentity{Login: raw.UserProfile.LoginName, Display: raw.UserProfile.DisplayName, NodeName: name}
		}
	}
	t.mu.Lock()
	t.whoisAt[ip], t.whoisVal[ip] = time.Now(), id
	t.mu.Unlock()
	return id
}

var loginURLRe = regexp.MustCompile(`https://login\.tailscale\.com/\S+`)

// StartLogin chạy `tailscale login` và mở trang đăng nhập trong trình duyệt.
func (t *tailscale) StartLogin() error {
	exe := tailscaleExe()
	if exe == "" {
		return os.ErrNotExist
	}
	t.mu.Lock()
	if t.loginBusy {
		t.mu.Unlock()
		return nil
	}
	t.loginBusy = true
	t.mu.Unlock()
	cmd := exec.Command(exe, "login", "--timeout=10m")
	platform.ConfigureCmd(cmd)
	pr, pw, _ := os.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	if err := cmd.Start(); err != nil {
		t.mu.Lock()
		t.loginBusy = false
		t.mu.Unlock()
		return err
	}
	pw.Close()
	go func() {
		sc := bufio.NewScanner(pr)
		opened := false
		for sc.Scan() {
			if u := loginURLRe.FindString(sc.Text()); u != "" && !opened {
				opened = true
				openBrowser(u)
			}
		}
		cmd.Wait()
		t.mu.Lock()
		t.loginBusy = false
		t.statusAt = time.Time{}
		t.mu.Unlock()
	}()
	return nil
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		if platform.IsSystem() {
			platform.RunAsSessionUser(filepath.Join(os.Getenv("SystemRoot"), "System32", "rundll32.exe"), "url.dll,FileProtocolHandler", url)
			return
		}
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	cmd.Start()
}
