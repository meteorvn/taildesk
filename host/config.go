package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

// Device là một thiết bị client đã ghép nối bằng mã PIN.
type Device struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	TokenHash string    `json:"tokenHash"`
	Created   time.Time `json:"created"`
	LastSeen  time.Time `json:"lastSeen"`
}

// Config là toàn bộ cài đặt của host, lưu ở %APPDATA%\TailDesk\config.json.
type Config struct {
	HostID         string    `json:"hostId"`
	Name           string    `json:"name"`
	Port           int       `json:"port"`    // HTTP (giao diện + bắt tay WebRTC)
	UDPPort        int       `json:"udpPort"` // toàn bộ luồng media đi qua một cổng UDP này
	AllowLAN       bool      `json:"allowLan"`
	AllowTailscale bool      `json:"allowTailscale"`
	TailscaleAuto  bool      `json:"tailscaleAuto"`  // tự cho phép thiết bị cùng tài khoản Tailscale, không cần PIN
	AllowedLogins  []string  `json:"allowedLogins"`  // thêm tài khoản Tailscale khác được phép
	TailscaleHTTPS bool      `json:"tailscaleHttps"` // xin chứng chỉ HTTPS cho tên máy …ts.net (tên máy sẽ nằm trong sổ chứng chỉ công khai)
	NoDirect       bool      `json:"noDirect"`       // tắt đường truyền trực tiếp qua Internet (chỉ dùng LAN và Tailscale cho hình/tiếng)
	FFmpegPath     string    `json:"ffmpegPath"`
	DefaultFPS     int       `json:"defaultFps"`
	DefaultKbps    int       `json:"defaultKbps"`
	DefaultMode    string    `json:"defaultMode"`
	Audio          bool      `json:"audio"`
	Devices        []Device  `json:"devices"`
	Encoders       []Encoder `json:"encoders,omitempty"` // kết quả dò encoder lần gần nhất
	EncodersFFmpeg string    `json:"encodersFfmpeg,omitempty"`
}

type ConfigStore struct {
	mu   sync.Mutex
	path string
	c    Config
}

func configDir() string {
	if runtime.GOOS == "windows" {
		if d := os.Getenv("APPDATA"); d != "" {
			return filepath.Join(d, "TailDesk")
		}
	}
	d, _ := os.UserConfigDir()
	return filepath.Join(d, "taildesk")
}

func defaultConfig() Config {
	name, _ := os.Hostname()
	return Config{
		HostID: randomHex(8), Name: name, Port: 4199, UDPPort: 4198,
		AllowLAN: true, AllowTailscale: true, TailscaleAuto: true,
		DefaultFPS: 60, DefaultKbps: 30000, DefaultMode: "gaming", Audio: true,
	}
}

func LoadConfig() *ConfigStore {
	dir := configDir()
	os.MkdirAll(dir, 0o700)
	s := &ConfigStore{path: filepath.Join(dir, "config.json"), c: defaultConfig()}
	if b, err := os.ReadFile(s.path); err == nil {
		json.Unmarshal(b, &s.c)
	}
	if s.c.HostID == "" {
		s.c.HostID = randomHex(8)
	}
	// Cổng cũ 47990/47998 trùng với Sunshine/Moonlight → tự chuyển sang cổng mới.
	// Từ bản 1.4.0 cổng mặc định là 4199/TCP và 4198/UDP: cấu hình đang dùng cổng mặc định cũ được chuyển theo.
	if s.c.Port == 0 || s.c.Port == 47990 || s.c.Port == 41990 {
		s.c.Port = 4199
	}
	if s.c.UDPPort == 0 || s.c.UDPPort == 47998 || s.c.UDPPort == 41998 {
		s.c.UDPPort = 4198
	}
	s.saveLocked()
	return s
}

func (s *ConfigStore) Get() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.c
	c.Devices = append([]Device(nil), s.c.Devices...)
	c.AllowedLogins = append([]string(nil), s.c.AllowedLogins...)
	return c
}

func (s *ConfigStore) Update(f func(c *Config)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(&s.c)
	s.saveLocked()
}

func (s *ConfigStore) saveLocked() {
	b, _ := json.MarshalIndent(s.c, "", "  ")
	tmp := s.path + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		os.Rename(tmp, s.path)
	}
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func randomPIN() string {
	n, _ := rand.Int(rand.Reader, big.NewInt(1000000))
	s := n.String()
	for len(s) < 6 {
		s = "0" + s
	}
	return s
}
