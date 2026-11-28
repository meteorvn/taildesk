package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeTestCert(t *testing.T, dir, name string, validFor time.Duration) (crt, key string) {
	t.Helper()
	priv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(validFor)}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	kb, _ := x509.MarshalECPrivateKey(priv)
	crt, key = filepath.Join(dir, "tailscale.crt"), filepath.Join(dir, "tailscale.key")
	os.WriteFile(crt, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
	os.WriteFile(key, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0o600)
	return
}

// HTTP và HTTPS phải cùng chạy trên một cổng, giữ đúng địa chỉ người gọi, và chọn đúng chứng chỉ.
func TestOnePortHTTPAndHTTPS(t *testing.T) {
	dir := t.TempDir()
	m := newTLSManager(dir, t.Logf)
	if m.self == nil {
		t.Fatal("không tạo được chứng chỉ tự ký")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	plain, secure := splitTLS(ln)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		fmt.Fprintf(w, "tls=%v ip=%s body=%d", r.TLS != nil, host, len(body))
	})}
	go srv.Serve(plain)
	go srv.Serve(tls.NewListener(secure, m.config()))
	defer srv.Close()
	addr := ln.Addr().String()

	var served *x509.Certificate
	client := func(sni string) *http.Client {
		return &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{
			InsecureSkipVerify: true, ServerName: sni,
			VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
				served, _ = x509.ParseCertificate(raw[0])
				return nil
			},
		}}}
	}
	get := func(c *http.Client, url string, body []byte) string {
		t.Helper()
		var resp *http.Response
		var err error
		if body != nil {
			resp, err = c.Post(url, "application/octet-stream", bytes.NewReader(body))
		} else {
			resp, err = c.Get(url)
		}
		if err != nil {
			t.Fatalf("%s: %v", url, err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	big := make([]byte, 300_000) // lớn hơn bộ đệm dò giao thức nhiều lần

	c := client("")
	if got := get(c, "http://"+addr+"/", nil); got != "tls=false ip=127.0.0.1 body=0" {
		t.Errorf("HTTP: %q", got)
	}
	if got := get(c, "http://"+addr+"/", big); got != "tls=false ip=127.0.0.1 body=300000" {
		t.Errorf("HTTP POST lớn: %q", got)
	}
	if got := get(c, "https://"+addr+"/", nil); got != "tls=true ip=127.0.0.1 body=0" {
		t.Errorf("HTTPS: %q", got)
	}
	if got := get(c, "https://"+addr+"/", big); got != "tls=true ip=127.0.0.1 body=300000" {
		t.Errorf("HTTPS POST lớn: %q", got)
	}
	if served == nil || !strings.HasPrefix(served.Subject.CommonName, "TailDesk ") {
		t.Errorf("truy cập bằng IP phải nhận chứng chỉ tự ký, nhận %v", served)
	}

	// Có chứng chỉ Tailscale: chỉ đưa ra khi trình duyệt gọi đúng tên máy.
	const name = "may-ban.tail1234.ts.net"
	crt, key := writeTestCert(t, dir, name, 60*24*time.Hour)
	if !m.loadTS(name, crt, key) {
		t.Fatal("không nạp được chứng chỉ Tailscale")
	}
	if m.TrustedName() != name || m.State()["state"] != "ok" {
		t.Errorf("trạng thái sai: %v", m.State())
	}
	get(client(name), "https://"+addr+"/", nil)
	if served.Subject.CommonName != name {
		t.Errorf("gọi bằng tên Tailscale phải nhận chứng chỉ Tailscale, nhận %q", served.Subject.CommonName)
	}
	get(client("MAY-BAN.tail1234.ts.net"), "https://"+addr+"/", nil)
	if served.Subject.CommonName != name {
		t.Errorf("tên viết hoa vẫn phải khớp, nhận %q", served.Subject.CommonName)
	}
	get(client("may-khac.example"), "https://"+addr+"/", nil)
	if !strings.HasPrefix(served.Subject.CommonName, "TailDesk ") {
		t.Errorf("tên khác phải nhận chứng chỉ tự ký, nhận %q", served.Subject.CommonName)
	}

	// Người dùng chưa bật (hoặc vừa tắt) chứng chỉ Tailscale → không dùng, không gọi Tailscale.
	m.enabled = func() bool { return false }
	if _, ok := m.refreshTS(); !ok || m.TrustedName() != "" || m.State()["state"] != "disabled" {
		t.Errorf("tắt công tắc phải bỏ chứng chỉ Tailscale: %v", m.State())
	}
	get(client(name), "https://"+addr+"/", nil)
	if !strings.HasPrefix(served.Subject.CommonName, "TailDesk ") {
		t.Errorf("đã tắt mà vẫn đưa chứng chỉ Tailscale: %q", served.Subject.CommonName)
	}

	// Chứng chỉ sắp hết hạn hoặc sai tên thì không dùng.
	crt, key = writeTestCert(t, dir, name, 10*time.Minute)
	if m.loadTS(name, crt, key) {
		t.Error("chứng chỉ còn 10 phút không được nạp")
	}
	crt, key = writeTestCert(t, dir, "ten-khac.ts.net", 60*24*time.Hour)
	if m.loadTS(name, crt, key) {
		t.Error("chứng chỉ sai tên không được nạp")
	}
}

// Chứng chỉ tự ký phải giữ nguyên giữa các lần chạy (trình duyệt chỉ hỏi một lần).
func TestSelfSignedPersists(t *testing.T) {
	dir := t.TempDir()
	a, err := loadOrCreateSelfSigned(dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := loadOrCreateSelfSigned(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.Certificate[0], b.Certificate[0]) {
		t.Error("chứng chỉ tự ký bị tạo lại ở lần chạy sau")
	}
	leaf, _ := x509.ParseCertificate(a.Certificate[0])
	if leaf.IsCA {
		t.Error("chứng chỉ tự ký không được là CA")
	}
	if time.Until(leaf.NotAfter) < 800*24*time.Hour {
		t.Errorf("hạn dùng quá ngắn: %v", leaf.NotAfter)
	}
}

// Kết nối im lặng hoặc đóng sớm không được làm treo cổng.
func TestLoopbackOrigin(t *testing.T) {
	for o, want := range map[string]bool{
		"http://127.0.0.1:41990": true, "https://127.0.0.1:41990": true, "http://localhost:41990": true, "https://[::1]:41990": true,
		"http://127.0.0.1.evil.example": false, "http://192.168.1.5:41990": false, "https://may.tail1.ts.net:41990": false, "null": false, "file://": false,
	} {
		if got := loopbackOrigin(o); got != want {
			t.Errorf("loopbackOrigin(%q) = %v, muốn %v", o, got, want)
		}
	}
}

func TestSplitTLSClosedEarly(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	plain, secure := splitTLS(ln)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") })}
	go srv.Serve(plain)
	defer srv.Close()
	for i := 0; i < 20; i++ { // mở rồi đóng ngay, không gửi gì
		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		c.Close()
	}
	idle, _ := net.Dial("tcp", ln.Addr().String()) // mở và để im
	defer idle.Close()
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Get("http://" + ln.Addr().String() + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	secure.Close()
	if _, err := plain.Accept(); err == nil {
		t.Error("đóng một phía phải đóng cả cổng")
	}
}
