package main

// HTTPS cho bản web.
//
// Trình duyệt chỉ cho trang web dùng camera, micro, clipboard… khi trang chạy HTTPS. Vì vậy host
// phục vụ CẢ HTTP lẫn HTTPS trên cùng một cổng (41990): byte đầu tiên của kết nối cho biết đó là
// TLS (0x16) hay HTTP thường. Không cần mở thêm cổng hay thêm luật tường lửa.
//
// Chứng chỉ:
//   - Tên Tailscale (may.tailxxxx.ts.net): chứng chỉ Let's Encrypt lấy qua `tailscale cert`
//     → trình duyệt tin ngay, không cảnh báo. Cần bật "HTTPS Certificates" trong Tailscale.
//     Chỉ xin khi người dùng bật trong bảng điều khiển: mỗi chứng chỉ được ghi vào sổ công khai
//     (Certificate Transparency) kèm tên máy, không rút lại được.
//   - Mọi địa chỉ khác (IP LAN, IP 100.x): chứng chỉ tự ký → trình duyệt cảnh báo một lần.

import (
	"bufio"
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"log"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ---------- Một cổng, hai giao thức ----------

type sniffConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *sniffConn) Read(p []byte) (int, error) { return c.r.Read(p) }

type chanListener struct {
	addr net.Addr
	ch   chan net.Conn
	done chan struct{}
	stop func()
}

func (l *chanListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}
func (l *chanListener) Close() error   { l.stop(); return nil }
func (l *chanListener) Addr() net.Addr { return l.addr }

// splitTLS chia một cổng TCP thành hai "cổng ảo": kết nối HTTP thường và kết nối TLS.
func splitTLS(ln net.Listener) (plain, secure net.Listener) {
	done := make(chan struct{})
	var once sync.Once
	stop := func() { once.Do(func() { close(done); ln.Close() }) }
	p := &chanListener{addr: ln.Addr(), ch: make(chan net.Conn), done: done, stop: stop}
	s := &chanListener{addr: ln.Addr(), ch: make(chan net.Conn), done: done, stop: stop}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				select {
				case <-done:
					return
				default:
				}
				var ne net.Error
				if errors.As(err, &ne) && ne.Timeout() {
					continue
				}
				if errors.Is(err, net.ErrClosed) {
					stop()
					return
				}
				time.Sleep(50 * time.Millisecond) // lỗi tạm (hết handle…) – thử lại
				continue
			}
			go func() {
				// Chờ byte đầu tối đa 10 giây để một kết nối im lặng không giữ chỗ mãi.
				c.SetReadDeadline(time.Now().Add(10 * time.Second))
				br := bufio.NewReaderSize(c, 2048)
				b, err := br.Peek(1)
				if err != nil {
					c.Close()
					return
				}
				c.SetReadDeadline(time.Time{})
				dst := p
				if b[0] == 0x16 { // bản ghi TLS Handshake (ClientHello)
					dst = s
				}
				select {
				case dst.ch <- &sniffConn{Conn: c, r: br}:
				case <-done:
					c.Close()
				}
			}()
		}
	}()
	return p, s
}

// ---------- Chứng chỉ ----------

type tlsManager struct {
	dir     string
	logf    func(string, ...any)
	kick    chan struct{}
	enabled func() bool // người dùng đã bật "Dùng chứng chỉ HTTPS của Tailscale" chưa

	mu        sync.RWMutex
	self      *tls.Certificate
	ts        *tls.Certificate
	tsName    string
	tsState   string // disabled | none | stopped | off | wait | ok | error
	tsErr     string
	tsExpires time.Time
}

func newTLSManager(dir string, logf func(string, ...any)) *tlsManager {
	m := &tlsManager{dir: dir, logf: logf, kick: make(chan struct{}, 1), tsState: "disabled"}
	os.MkdirAll(dir, 0o700)
	if c, err := loadOrCreateSelfSigned(dir); err == nil {
		m.self = c
	} else {
		logf("HTTPS: không tạo được chứng chỉ tự ký: %v", err)
	}
	return m
}

func (m *tlsManager) config() *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		NextProtos: []string{"http/1.1"},
		GetCertificate: func(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
			m.mu.RLock()
			defer m.mu.RUnlock()
			if m.ts != nil && strings.EqualFold(strings.TrimSuffix(h.ServerName, "."), m.tsName) {
				return m.ts, nil
			}
			if m.self != nil {
				return m.self, nil
			}
			return nil, errors.New("chưa có chứng chỉ")
		},
	}
}

// TrustedName trả về tên máy có chứng chỉ được trình duyệt tin (rỗng nếu chưa có).
func (m *tlsManager) TrustedName() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.ts == nil {
		return ""
	}
	return m.tsName
}

func (m *tlsManager) State() map[string]any {
	m.mu.RLock()
	defer m.mu.RUnlock()
	st := map[string]any{"selfSigned": m.self != nil, "state": m.tsState, "name": "", "error": m.tsErr}
	if m.ts != nil {
		st["name"] = m.tsName
		st["expires"] = m.tsExpires
	}
	return st
}

// Recheck yêu cầu kiểm tra lại chứng chỉ Tailscale ngay (nút trong bảng điều khiển).
func (m *tlsManager) Recheck() {
	select {
	case m.kick <- struct{}{}:
	default:
	}
}

func (m *tlsManager) setTS(state, msg string) {
	m.mu.Lock()
	changed := m.tsState != state || m.tsErr != msg
	m.tsState, m.tsErr = state, msg
	m.mu.Unlock()
	if changed && msg != "" {
		m.logf("HTTPS qua Tailscale: %s", msg)
	}
}

// loop giữ chứng chỉ Tailscale luôn mới. Chạy nền suốt đời chương trình.
func (m *tlsManager) loop() {
	fails := 0
	for {
		wait, ok := m.refreshTS()
		if ok {
			fails = 0
		} else if wait == 0 { // lỗi khi xin chứng chỉ: giãn dần để không vượt hạn mức của Let's Encrypt
			fails++
			wait = []time.Duration{15 * time.Minute, time.Hour, 6 * time.Hour}[min(fails, 3)-1]
		}
		select {
		case <-time.After(wait):
		case <-m.kick:
			fails = 0
			ts.Forget()
		}
	}
}

// refreshTS thử lấy/gia hạn chứng chỉ. Trả về thời gian chờ tới lần sau (0 = lỗi, để loop tự giãn).
func (m *tlsManager) refreshTS() (time.Duration, bool) {
	if m.enabled == nil || !m.enabled() {
		m.mu.Lock()
		m.ts, m.tsName, m.tsState, m.tsErr = nil, "", "disabled", ""
		m.mu.Unlock()
		return time.Hour, true // bật công tắc sẽ đánh thức ngay qua Recheck
	}
	m.mu.Lock()
	if m.tsState == "disabled" {
		m.tsState = "wait"
	}
	m.mu.Unlock()
	st := ts.Status()
	switch {
	case !st.Installed:
		m.setTS("none", "")
		return 30 * time.Minute, true
	case !st.Running:
		m.setTS("stopped", "")
		return 2 * time.Minute, true
	case len(st.CertDomains) == 0:
		m.setTS("off", "")
		return 10 * time.Minute, true
	}
	name := st.CertDomains[0]
	for _, d := range st.CertDomains {
		if strings.EqualFold(d, st.DNSName) {
			name = d
		}
	}
	crt, key := filepath.Join(m.dir, "tailscale.crt"), filepath.Join(m.dir, "tailscale.key")
	// Có sẵn chứng chỉ còn hạn từ lần chạy trước → dùng ngay trong lúc chờ Tailscale trả lời.
	m.loadTS(name, crt, key)
	out, err := runTSAll(3*time.Minute, "cert", "--cert-file", crt, "--key-file", key, name)
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		if len(msg) > 300 {
			msg = msg[:300]
		}
		if m.TrustedName() == "" {
			m.setTS("error", "không lấy được chứng chỉ cho "+name+": "+msg)
		}
		return 0, false
	}
	if !m.loadTS(name, crt, key) {
		m.setTS("error", "chứng chỉ Tailscale vừa lấy không đọc được")
		return 0, false
	}
	return 12 * time.Hour, true
}

func (m *tlsManager) loadTS(name, crt, key string) bool {
	c, err := tls.LoadX509KeyPair(crt, key)
	if err != nil {
		return false
	}
	leaf, err := x509.ParseCertificate(c.Certificate[0])
	if err != nil || leaf.VerifyHostname(name) != nil || time.Until(leaf.NotAfter) < time.Hour {
		return false
	}
	c.Leaf = leaf
	m.mu.Lock()
	first := m.ts == nil || m.tsName != name
	m.ts, m.tsName, m.tsExpires = &c, name, leaf.NotAfter
	m.tsState, m.tsErr = "ok", ""
	m.mu.Unlock()
	if first {
		m.logf("HTTPS qua Tailscale sẵn sàng: https://%s (chứng chỉ hết hạn %s, tự gia hạn)", name, leaf.NotAfter.Format("02/01/2006"))
	}
	return true
}

// loadOrCreateSelfSigned: chứng chỉ tự ký được giữ lại giữa các lần chạy, để trình duyệt chỉ phải
// hỏi "vẫn tiếp tục?" một lần chứ không phải mỗi lần khởi động lại TailDesk.
func loadOrCreateSelfSigned(dir string) (*tls.Certificate, error) {
	crt, key := filepath.Join(dir, "self.crt"), filepath.Join(dir, "self.key")
	if c, err := tls.LoadX509KeyPair(crt, key); err == nil {
		if leaf, err := x509.ParseCertificate(c.Certificate[0]); err == nil && time.Until(leaf.NotAfter) > 30*24*time.Hour {
			c.Leaf = leaf
			return &c, nil
		}
	}
	certPEM, keyPEM, err := makeSelfSigned()
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(key, keyPEM, 0o600); err != nil {
		return nil, err
	}
	if err := os.WriteFile(crt, certPEM, 0o600); err != nil {
		return nil, err
	}
	c, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func makeSelfSigned() (certPEM, keyPEM []byte, err error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, nil, err
	}
	host, _ := os.Hostname()
	if host == "" {
		host = "taildesk"
	}
	tpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "TailDesk " + host, Organization: []string{"TailDesk (chứng chỉ tự ký)"}},
		NotBefore:             time.Now().Add(-24 * time.Hour),
		NotAfter:              time.Now().Add(820 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{host, "localhost"},
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, ad := range addrs {
			if n, ok := ad.(*net.IPNet); ok && (isLANIP(n.IP) || isTailscaleIP(n.IP)) {
				tpl.IPAddresses = append(tpl.IPAddresses, n.IP)
			}
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &priv.PublicKey, priv)
	if err != nil {
		return nil, nil, err
	}
	kb, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), nil
}

// quietTLSLog bỏ các dòng "TLS handshake error": trình duyệt luôn ngắt lần bắt tay đầu khi gặp
// chứng chỉ tự ký, đó không phải lỗi của TailDesk và chỉ làm rối nhật ký.
type quietTLSLog struct{}

func (quietTLSLog) Write(p []byte) (int, error) {
	if !bytes.Contains(p, []byte("TLS handshake error")) {
		log.Print(strings.TrimRight(string(p), "\n"))
	}
	return len(p), nil
}
