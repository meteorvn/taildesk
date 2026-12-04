// TailDesk Host – phần mềm điều khiển máy tính từ xa chỉ qua mạng LAN hoặc Tailscale.
package main

import (
	"crypto/tls"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/transport/v5"
	"github.com/pion/transport/v5/stdnet"

	"taildesk/host/internal/platform"
)

var Version = "1.5.1"

// App giữ toàn bộ trạng thái của host.
type App struct {
	cfg    *ConfigStore
	pins   *pinManager
	webDir string
	ffmpeg string
	ffver  string
	udpMux ice.UDPMux
	exeDir string
	tray   *platform.Tray
	tls    *tlsManager

	mu       sync.Mutex
	sessions map[string]*Session
	encoders []Encoder
	badAtt   map[string]bool // cách mã hoá đã biết là không chạy trên máy này

	// Chế độ "chỉ dùng màn hình ảo": cấu hình màn hình thật đã lưu và hẹn giờ bật lại.
	dispMu    sync.Mutex
	dispSaved []platform.SavedDisplay
	dispTimer *time.Timer
	vdMu      sync.Mutex          // tạo màn hình ảo (và tắt màn hình thật) lần lượt từng phiên một
	onlyDev   map[*Session]string // phiên đang ở chế độ "chỉ dùng màn hình ảo" → màn hình ảo của phiên đó

	// Tắt tiếng loa máy host khi có phiên chỉ muốn nghe trên thiết bị: nhiều phiên dùng chung một trạng thái.
	muteMu    sync.Mutex
	muteUsers map[*Session]bool
	mutePrev  bool

	camOwner *Session // phiên đang giữ camera ảo (chỉ một camera ảo trên máy)
	udpErr   string   // lý do không mở được cổng UDP cố định (rỗng = bình thường)
	diag     *netDiag // chẩn đoán mạng gần nhất (netdiag.go)

	// Micro mặc định của Windows đang được mượn cho micro của thiết bị (media_in.go).
	micMu    sync.Mutex
	micPrev  *platform.DefaultMic
	micOwner *Session

	micInstall extraInstall // tiến độ cài micro ảo từ bảng điều khiển (extras.go)
	probing    bool
	logs       []string
}

func (a *App) logf(format string, args ...any) {
	line := time.Now().Format("15:04:05 ") + fmt.Sprintf(format, args...)
	log.Println(line)
	appendLogFile(line)
	a.mu.Lock()
	a.logs = append(a.logs, line)
	if len(a.logs) > 300 {
		a.logs = a.logs[len(a.logs)-300:]
	}
	a.mu.Unlock()
}

func (a *App) notify(title, msg string) {
	if a.tray != nil {
		a.tray.Notify(title, msg)
	}
}

func (a *App) Encoders() []Encoder {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]Encoder(nil), a.encoders...)
}

// ProbeEncoders dò lại encoder phần cứng (chạy nền, lưu kết quả vào cấu hình).
func (a *App) ProbeEncoders(force bool) {
	a.mu.Lock()
	if a.probing {
		a.mu.Unlock()
		return
	}
	cfg := a.cfg.Get()
	if !force && len(cfg.Encoders) > 0 && cfg.EncodersFFmpeg == encoderSig(a.ffver) {
		a.encoders = cfg.Encoders
		a.mu.Unlock()
		return
	}
	a.probing = true
	a.mu.Unlock()
	a.logf("Đang dò bộ mã hoá phần cứng…")
	encs := probeEncoders(a.ffmpeg, a.logf)
	a.mu.Lock()
	a.encoders, a.probing = encs, false
	a.badAtt = nil // dò lại → thử lại mọi cách mã hoá
	a.mu.Unlock()
	a.cfg.Update(func(c *Config) { c.Encoders, c.EncodersFFmpeg = encs, encoderSig(a.ffver) })
	a.logf("Codec dùng được: %v", codecsAvailable(encs))
}

// disableOtherDisplays: phiên s chỉ dùng màn hình ảo device → tắt mọi màn hình trừ màn hình ảo của MỌI phiên
// đang ở chế độ này (hai cửa sổ client = hai màn hình ảo đều phải được giữ). Nhớ cấu hình cũ để bật lại.
func (a *App) disableOtherDisplays(s *Session, device string) bool {
	a.dispMu.Lock()
	defer a.dispMu.Unlock()
	if a.dispTimer != nil { // phiên trước vừa ngắt, chưa kịp bật lại → giữ cấu hình gốc đã lưu
		a.dispTimer.Stop()
		a.dispTimer = nil
	}
	if a.onlyDev == nil {
		a.onlyDev = map[*Session]string{}
	}
	keep := []string{}
	for o, d := range a.onlyDev {
		if o != s {
			keep = append(keep, d)
		}
	}
	sort.Strings(keep)
	keep = append(keep, device)
	saved := platform.DisableOtherDisplays(keep...)
	if len(saved) == 0 && len(a.dispSaved) == 0 {
		return false
	}
	a.onlyDev[s] = device
	if len(a.dispSaved) == 0 {
		a.dispSaved = saved
	}
	a.logf("Đã tắt %d màn hình thật, chỉ còn %d màn hình ảo", len(saved), len(keep))
	return true
}

// releaseOnly: phiên s không còn dùng chế độ "chỉ màn hình ảo". Phiên cuối cùng rời đi thì bật lại màn hình thật.
// now=true: bật lại ngay (màn hình ảo hỏng), ngược lại chờ 2 giây.
func (a *App) releaseOnly(s *Session, now bool) {
	a.dispMu.Lock()
	_, ok := a.onlyDev[s]
	delete(a.onlyDev, s)
	last := len(a.onlyDev) == 0
	a.dispMu.Unlock()
	if !ok || !last {
		return
	}
	if now {
		a.restoreDisplaysNow()
	} else {
		a.restoreDisplaysLater()
	}
}

func (a *App) restoreDisplaysNow() {
	a.dispMu.Lock()
	saved := a.dispSaved
	a.dispSaved, a.dispTimer = nil, nil
	a.dispMu.Unlock()
	if len(saved) > 0 {
		platform.RestoreDisplays(saved)
		a.logf("Đã bật lại màn hình thật")
	}
}

// restoreDisplaysLater bật lại màn hình thật sau 2 giây (Windows thường tự bật khi màn hình ảo bị rút;
// nếu trong lúc đó có phiên mới cũng chỉ dùng màn hình ảo thì việc bật lại được huỷ).
func (a *App) restoreDisplaysLater() {
	a.dispMu.Lock()
	defer a.dispMu.Unlock()
	if a.dispTimer != nil {
		a.dispTimer.Stop()
	}
	a.dispTimer = time.AfterFunc(2*time.Second, a.restoreDisplaysNow)
}

func (a *App) attemptBad(key string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.badAtt[key]
}

// markAttempts ghi nhớ: các cách trong failed hỏng trong khi cách good chạy được.
func (a *App) markAttempts(failed []string, good string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.badAtt == nil {
		a.badAtt = map[string]bool{}
	}
	for _, k := range failed {
		a.badAtt[k] = true
	}
	delete(a.badAtt, good)
}

func (a *App) addSession(s *Session) {
	a.mu.Lock()
	a.sessions[s.ID] = s
	a.mu.Unlock()
	a.updateTooltip()
}

func (a *App) removeSession(s *Session, reason string) {
	a.mu.Lock()
	_, ok := a.sessions[s.ID]
	delete(a.sessions, s.ID)
	a.mu.Unlock()
	if ok {
		a.logf("Đã ngắt %s: %s", s.Caller.Name, reason)
		a.notify("TailDesk", s.Caller.Name+" đã ngắt kết nối")
	}
	a.updateTooltip()
}

func (a *App) Sessions() []*Session {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []*Session
	for _, s := range a.sessions {
		out = append(out, s)
	}
	return out
}

func (a *App) updateTooltip() {
	if a.tray == nil {
		return
	}
	n := len(a.Sessions())
	if n == 0 {
		a.tray.SetTooltip("TailDesk – sẵn sàng")
	} else {
		a.tray.SetTooltip(fmt.Sprintf("TailDesk – %d thiết bị đang điều khiển", n))
	}
}

// Hai loại cửa sổ của TailDesk trên PC: bảng điều khiển ("admin") và kết nối tới máy khác ("client").
var windowLinks = map[string]string{"admin": "TailDesk Admin.lnk", "client": "TailDesk Client.lnk"}

func localDataDir() string {
	if d := os.Getenv("LOCALAPPDATA"); d != "" {
		return filepath.Join(d, "TailDesk")
	}
	return configDir()
}

// openWindowDirect mở cửa sổ ngay từ tiến trình này.
func openWindowDirect(kind string, port int) {
	if kind == "client" {
		platform.OpenClientWindow(fmt.Sprintf("http://127.0.0.1:%d/?pc=1", port), filepath.Join(localDataDir(), "client-profile"))
		return
	}
	platform.OpenAppWindow(fmt.Sprintf("http://127.0.0.1:%d/admin", port))
}

// openWindow mở cửa sổ; nếu TailDesk đang chạy quyền Admin thì đi qua lối tắt do bộ cài tạo,
// để trình duyệt nhúng chạy bằng quyền người dùng thường.
func (a *App) openWindow(kind string) {
	if platform.IsSystem() { // không mở trình duyệt bằng quyền hệ thống: nhờ một tiến trình quyền người dùng mở giúp
		exe, _ := os.Executable()
		if err := platform.RunAsSessionUser(exe, map[string]string{"admin": "-open", "client": "-client"}[kind]); err != nil {
			a.logf("Không mở được cửa sổ bằng quyền người dùng: %v", err)
		}
		return
	}
	if platform.Elevated() {
		lnk := filepath.Join(a.exeDir, windowLinks[kind])
		if _, err := os.Stat(lnk); err == nil && platform.ShellOpen(lnk) {
			return
		}
	}
	openWindowDirect(kind, a.cfg.Get().Port)
}

// liveNet đọc lại danh sách card mạng mỗi lần được hỏi.
type liveNet struct {
	*stdnet.Net
	mu sync.Mutex
}

func (n *liveNet) Interfaces() ([]*transport.Interface, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.Net.UpdateInterfaces()
	return n.Net.Interfaces()
}

// quit dọn dẹp rồi thoát. code 0 = người dùng chủ động thoát (dịch vụ sẽ không tự chạy lại ngay).
func (a *App) quit(code int) {
	for _, s := range a.Sessions() {
		s.Close("Máy host đã tắt TailDesk")
	}
	a.restoreDisplaysNow() // không để màn hình thật bị tắt khi TailDesk thoát
	a.restoreMic(nil)
	time.Sleep(300 * time.Millisecond)
	os.Exit(code)
}

// askQuit nhờ bản TailDesk đang chạy (quyền thường) thoát để bản quyền hệ thống thay thế.
func askQuit(port int) {
	c := &http.Client{Timeout: 3 * time.Second}
	if resp, err := c.Post(fmt.Sprintf("http://127.0.0.1:%d/api/admin/quit", port), "application/json", strings.NewReader("{}")); err == nil {
		resp.Body.Close()
	}
}

// desktopLoop (chế độ dịch vụ): Windows chuyển giữa màn hình làm việc và desktop bảo mật (màn hình khoá, hộp thoại
// xin quyền) → khởi động lại bộ chụp hình trên desktop mới để thiết bị thấy và điều khiển được nó.
func (a *App) desktopLoop() {
	last := "Default"
	for {
		time.Sleep(200 * time.Millisecond)
		name, ok := platform.InputDesktop()
		if !ok || name == "" || name == last {
			continue
		}
		a.logf("Windows chuyển sang desktop “%s” (trước đó “%s”) – chuyển bộ chụp hình theo", name, last)
		last = name
		for _, s := range a.Sessions() {
			if s.videoUp.Load() {
				go s.startVideo()
			}
		}
	}
}

func main() {
	// Gọi nội bộ: đặt FFmpeg lên desktop đang hiển thị (chế độ dịch vụ) – xem platform.RunOnDesktop.
	if len(os.Args) > 3 && os.Args[1] == "-ondesk" {
		platform.RunOnDesktop(os.Args[2], os.Args[3], os.Args[4:])
		return
	}
	if len(os.Args) > 1 && serviceCommand(os.Args[1]) {
		return
	}
	// Dịch vụ chạy TailDesk ở phiên chỉ có màn hình đăng nhập: thư mục cấu hình của người dùng được truyền qua tham số.
	for i, a := range os.Args[:len(os.Args)-1] {
		if a == "-appdata" || a == "--appdata" {
			os.Setenv("APPDATA", os.Args[i+1])
		}
	}
	webFlag := flag.String("web", "", "thư mục giao diện web (mặc định: ./web cạnh file chạy)")
	noTray := flag.Bool("notray", false, "không hiện biểu tượng khay hệ thống")
	openUI := flag.Bool("open", false, "mở bảng điều khiển khi khởi động")
	openClient := flag.Bool("client", false, "mở cửa sổ kết nối tới máy khác")
	sysFlag := flag.Bool("system", false, "do dịch vụ TailDesk khởi động (quyền hệ thống)")
	flag.String("appdata", "", "thư mục cấu hình (dịch vụ truyền khi chạy ở màn hình đăng nhập)")
	autoFlag := flag.Bool("autostart", false, "tự chạy lúc đăng nhập: nếu TailDesk đã chạy sẵn thì thoát, không mở cửa sổ")
	flag.Parse()
	sysMode := *sysFlag && platform.IsSystem()
	initLogFiles()

	platform.EnableDPIAwareness()
	tuneNote := platform.TuneSelf()
	exe, _ := os.Executable()
	exeDir := filepath.Dir(exe)

	cfg := LoadConfig()
	const instName = "Global\\TailDeskHost"
	// Lỗi nghiêm trọng làm chương trình dừng được ghi ra file để xem lại (ứng dụng không có cửa sổ dòng lệnh).
	if f, err := os.OpenFile(filepath.Join(configDir(), "crash.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
		debug.SetCrashOutput(f, debug.CrashOptions{})
	}
	// Người dùng mở TailDesk bằng tay (menu Start) nên tiến trình này chỉ có quyền thường. Nếu máy có dịch vụ TailDesk
	// hoặc tác vụ tự chạy quyền quản trị thì nhờ chúng chạy bản đủ quyền, tiến trình này chỉ mở cửa sổ.
	if !sysMode && !*autoFlag && !platform.Elevated() && !platform.OtherInstance(instName) {
		asked := false
		if serviceState() == "running" {
			asked = askServiceStart()
		} else if runtime.GOOS == "windows" {
			cmd := exec.Command("schtasks", "/Run", "/TN", "TailDesk Host")
			platform.ConfigureCmd(cmd)
			asked = cmd.Run() == nil
		}
		for i := 0; asked && i < 32 && !platform.OtherInstance(instName); i++ {
			time.Sleep(250 * time.Millisecond)
		}
	}
	if sysMode && flag.Lookup("appdata").Value.String() == "" {
		rememberAppdata()
	}
	if !platform.SingleInstance(instName) {
		if !sysMode {
			if *autoFlag { // dịch vụ đã chạy TailDesk trước rồi
				return
			}
			// TailDesk đã chạy sẵn: chỉ mở cửa sổ được yêu cầu rồi thoát.
			kind := "admin"
			if *openClient {
				kind = "client"
			}
			openWindowDirect(kind, cfg.Get().Port)
			return
		}
		// Bản quyền hệ thống (dịch vụ) thay cho bản quyền thường đang chạy: nhờ bản kia thoát rồi nhận chỗ.
		askQuit(cfg.Get().Port)
		for i := 0; i < 16 && platform.OtherInstance(instName); i++ {
			time.Sleep(250 * time.Millisecond)
		}
		if platform.OtherInstance(instName) { // bản kia không chịu thoát (bản cũ, đang treo…) → tắt hẳn
			platform.KillOtherInstances()
			for i := 0; i < 20 && platform.OtherInstance(instName); i++ {
				time.Sleep(250 * time.Millisecond)
			}
		}
		if !platform.SingleInstance(instName) {
			os.Exit(3)
		}
	}
	logFile, _ := os.OpenFile(filepath.Join(configDir(), "taildesk.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if logFile != nil {
		log.SetOutput(logFile)
	}
	// Ghi lại lỗi nghiêm trọng (nếu chương trình bị dừng đột ngột) để dễ tìm nguyên nhân.
	if crash, err := os.OpenFile(filepath.Join(configDir(), "crash.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
		debug.SetCrashOutput(crash, debug.CrashOptions{})
	}

	a := &App{cfg: cfg, pins: newPinManager(), sessions: map[string]*Session{}, exeDir: exeDir}
	a.webDir = *webFlag
	if a.webDir == "" {
		a.webDir = filepath.Join(exeDir, "web")
	}
	a.ffmpeg = findFFmpeg(cfg.Get().FFmpegPath)
	a.ffver = ffmpegVersion(a.ffmpeg)
	if a.ffmpeg == "" {
		a.logf("CẢNH BÁO: không tìm thấy FFmpeg – hãy cài lại TailDesk")
	} else {
		a.logf("FFmpeg %s tại %s", a.ffver, a.ffmpeg)
	}
	go a.ProbeEncoders(false)
	go a.restoreMicAfterCrash()

	c := cfg.Get()
	// Sau khi cập nhật/khởi động lại, bản cũ có thể còn giữ cổng vài giây: thử lại trước khi bỏ cuộc.
	var udp *net.UDPConn
	var uerr error
	for try := 0; try < 10; try++ {
		if udp, uerr = net.ListenUDP("udp", &net.UDPAddr{Port: c.UDPPort}); uerr == nil {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if uerr == nil {
		udp.SetReadBuffer(8 << 20)
		udp.SetWriteBuffer(8 << 20)
		// Danh sách địa chỉ mạng phải được đọc lại ở mỗi lần kết nối: mặc định thư viện chỉ đọc một lần lúc khởi động,
		// nên nếu TailDesk chạy trước khi mạng/Tailscale sẵn sàng (dịch vụ chạy rất sớm lúc bật máy) hoặc máy đổi địa chỉ
		// sau đó, mọi kết nối đều báo "máy host chưa có địa chỉ mạng hợp lệ".
		params := ice.UDPMuxParams{UDPConn: udp}
		if n, err := stdnet.NewNet(); err == nil {
			params.Net = &liveNet{Net: n}
		}
		a.udpMux = ice.NewUDPMuxDefault(params)
	} else {
		a.udpErr = uerr.Error()
		a.logf("KHÔNG mở được cổng UDP %d (%v). Thiết bị sẽ không kết nối được qua tường lửa – hãy tắt chương trình đang giữ cổng này hoặc khởi động lại máy", c.UDPPort, uerr)
	}

	// HTTP và HTTPS chạy chung một cổng (xem tls.go). HTTPS cần cho camera/micro trên bản web.
	a.tls = newTLSManager(filepath.Join(configDir(), "tls"), a.logf)
	a.tls.enabled = func() bool { return a.cfg.Get().TailscaleHTTPS }
	go a.tls.loop()
	srv := &http.Server{Addr: fmt.Sprintf(":%d", c.Port), Handler: a.routes(), ReadHeaderTimeout: 10 * time.Second, ErrorLog: log.New(quietTLSLog{}, "", 0)}
	ln, err := net.Listen("tcp", srv.Addr)
	for try := 0; err != nil && try < 10; try++ { // bản cũ vừa thoát có thể còn giữ cổng vài giây
		time.Sleep(500 * time.Millisecond)
		ln, err = net.Listen("tcp", srv.Addr)
	}
	if err != nil {
		a.logf("Lỗi máy chủ: %v", err)
		platform.MessageBox("TailDesk", fmt.Sprintf("Không mở được cổng %d vì một chương trình khác đang dùng cổng này.\n\nHãy tắt chương trình đó, hoặc đổi \"port\" trong file:\n%s\n\n%v", c.Port, filepath.Join(configDir(), "config.json"), err))
		os.Exit(1)
	}
	plainLn, tlsLn := splitTLS(ln)
	if tuneNote != "" {
		a.logf("Ưu tiên cho TailDesk: %s", tuneNote)
	}
	a.logf("TailDesk %s đang chạy: cổng %d (HTTP + HTTPS) và %d (UDP)", Version, c.Port, c.UDPPort)
	go func() { // chẩn đoán mạng sau khi Tailscale đã ổn định, rồi mỗi 6 giờ
		time.Sleep(30 * time.Second)
		for {
			a.runNetDiag(true)
			time.Sleep(6 * time.Hour)
		}
	}()
	switch platform.IntegrityNote() {
	case "system":
		platform.EnableDesktopFollow()
		a.logf("Quyền hệ thống (dịch vụ TailDesk): điều khiển được màn hình khoá, hộp thoại xin quyền và cửa sổ quyền quản trị")
		go a.desktopLoop()
	case "admin":
		a.logf("Quyền quản trị: điều khiển được cửa sổ quyền quản trị; màn hình khoá và hộp thoại xin quyền cần mục “Dịch vụ TailDesk” trong bộ cài")
	default:
		a.logf("Quyền thường: KHÔNG điều khiển được cửa sổ quyền quản trị, hộp thoại xin quyền và màn hình khoá – chạy lại bộ cài và chọn mục “Dịch vụ TailDesk”")
	}
	go func() {
		if err := srv.Serve(tls.NewListener(tlsLn, a.tls.config())); err != nil && err != http.ErrServerClosed {
			a.logf("Lỗi máy chủ HTTPS: %v", err)
		}
	}()
	go func() {
		if err := srv.Serve(plainLn); err != nil && err != http.ErrServerClosed {
			a.logf("Lỗi máy chủ: %v", err)
			os.Exit(1)
		}
	}()

	quit := func() { a.quit(0) }
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	go func() { <-sig; quit() }()

	if *openUI {
		go func() { time.Sleep(500 * time.Millisecond); a.openWindow("admin") }()
	}
	if *openClient {
		go func() { time.Sleep(500 * time.Millisecond); a.openWindow("client") }()
	}
	if *noTray {
		select {}
	}
	a.tray = &platform.Tray{
		IconPath: filepath.Join(exeDir, "taildesk.ico"),
		Tooltip:  "TailDesk – sẵn sàng",
		OnOpen:   func() { a.openWindow("admin") },
		Items: []platform.TrayItem{
			{Label: func() string { return "Mở TailDesk" }, OnClick: func() { a.openWindow("admin") }},
			{Label: func() string { return "Kết nối tới máy khác…" }, OnClick: func() { a.openWindow("client") }},
			{Label: func() string { p, _ := a.pins.Current(); return "Mã ghép nối: " + p[:3] + " " + p[3:] }, Disabled: true},
			{},
			{Label: func() string { return "Ngắt mọi kết nối" }, OnClick: func() {
				for _, s := range a.Sessions() {
					s.Close("Máy host đã ngắt kết nối")
				}
			}},
			{Label: func() string { return "Thoát TailDesk" }, OnClick: func() { a.tray.Quit(); quit() }},
		},
	}
	a.tray.Run()
	quit()
}
