//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"taildesk/host/internal/platform"
)

// Dịch vụ TailDesk: một dịch vụ Windows nhỏ, việc duy nhất là giữ cho TailDesk chạy bằng quyền hệ thống trong phiên
// của người dùng đang đăng nhập. Chạy như vậy thì TailDesk hiện và điều khiển được màn hình khoá, hộp thoại xin
// quyền (UAC) và các cửa sổ chạy quyền quản trị.

const serviceName = "TailDeskService"

func serviceLog(format string, args ...any) {
	dir := filepath.Join(os.Getenv("ProgramData"), "TailDesk")
	os.MkdirAll(dir, 0o755)
	p := filepath.Join(dir, "service.log")
	if st, err := os.Stat(p); err == nil && st.Size() > 512<<10 {
		os.Remove(p)
	}
	if f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
		fmt.Fprintf(f, "%s %s\r\n", time.Now().Format("2006-01-02 15:04:05"), fmt.Sprintf(format, args...))
		f.Close()
	}
}

func serviceDir() string { return filepath.Join(os.Getenv("ProgramData"), "TailDesk") }
func startFlag() string  { return filepath.Join(serviceDir(), "start.flag") }

// Thư mục cấu hình (%APPDATA%) của người dùng TailDesk, ghi nhớ để dịch vụ chạy được TailDesk cả ở phiên chỉ có màn hình
// đăng nhập (khi đó không có người dùng nào để hỏi thư mục này).
func readAppdata() string {
	b, _ := os.ReadFile(filepath.Join(serviceDir(), "appdata.txt"))
	d := strings.TrimSpace(string(b))
	if st, err := os.Stat(filepath.Join(d, "TailDesk")); d == "" || err != nil || !st.IsDir() {
		return ""
	}
	return d
}

func rememberAppdata() {
	d := os.Getenv("APPDATA")
	if d == "" || strings.Contains(strings.ToLower(d), `\systemprofile\`) {
		return
	}
	os.MkdirAll(serviceDir(), 0o755)
	os.WriteFile(filepath.Join(serviceDir(), "appdata.txt"), []byte(d), 0o644)
}

// askServiceStart (bản quyền thường gọi khi người dùng mở TailDesk bằng tay): nhờ dịch vụ chạy bản quyền hệ thống.
func askServiceStart() bool {
	os.MkdirAll(serviceDir(), 0o755)
	return os.WriteFile(startFlag(), []byte("1"), 0o644) == nil
}

type tdService struct{ exe string }

func (s *tdService) Execute(_ []string, req <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown | svc.AcceptSessionChange}
	serviceLog("Dịch vụ bắt đầu (%s)", Version)
	var child windows.Handle
	var childSess uint32
	var started time.Time
	fails, userQuit := 0, false
	var retryAt time.Time
	lastErr := ""
	kill := func() {
		if child != 0 {
			windows.TerminateProcess(child, 0)
			windows.CloseHandle(child)
			child = 0
		}
	}
	tick := time.NewTicker(1500 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case c := <-req:
			switch c.Cmd {
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending}
				kill()
				serviceLog("Dịch vụ dừng")
				return false, 0
			case svc.SessionChange:
				userQuit = false // đăng nhập/mở khoá/đổi người dùng → cho chạy lại
				retryAt = time.Time{}
			case svc.Interrogate:
				status <- c.CurrentStatus
			}
		case <-tick.C:
		}
		if child != 0 {
			if ev, _ := windows.WaitForSingleObject(child, 0); ev == windows.WAIT_OBJECT_0 {
				var code uint32
				windows.GetExitCodeProcess(child, &code)
				windows.CloseHandle(child)
				child = 0
				ran := time.Since(started)
				switch {
				case code == 0:
					userQuit = true // người dùng bấm "Thoát TailDesk" → chờ lần đăng nhập/mở khoá sau
					serviceLog("TailDesk đã thoát theo yêu cầu người dùng")
				case ran < 20*time.Second:
					fails++
					serviceLog("TailDesk dừng sau %v (mã %d), lần %d", ran.Round(time.Second), code, fails)
					if fails >= 5 { // hỏng liên tục → nghỉ 2 phút, để bản chạy quyền thường (nếu có) làm việc
						retryAt, fails = time.Now().Add(2*time.Minute), 0
					}
				default:
					fails = 0
					serviceLog("TailDesk dừng (mã %d) – chạy lại", code)
				}
			} else if sess, user := platform.ConsoleSession(); sess != 0xFFFFFFFF && sess != childSess {
				// Màn hình của máy đã chuyển sang phiên khác (đổi người dùng, Remote Desktop nối/ngắt, hoặc Windows tách phiên
				// đang khoá ra và hiện màn hình đăng nhập ở phiên mới). TailDesk phải chạy ở phiên đang gắn với màn hình thì
				// mới chụp và điều khiển được, nên chuyển theo – nhưng chỉ khi chắc chắn chạy được ở phiên mới.
				if user || readAppdata() != "" {
					serviceLog("Màn hình chuyển từ phiên %d sang phiên %d (đã có người dùng: %v) – chạy lại TailDesk ở phiên mới", childSess, sess, user)
					kill()
				}
			}
		}
		if os.Remove(startFlag()) == nil { // người dùng vừa mở TailDesk bằng tay → chạy lại bản quyền hệ thống ngay
			userQuit, retryAt, fails = false, time.Time{}, 0
		}
		if child == 0 && !userQuit && time.Now().After(retryAt) {
			h, sess, err := platform.StartSystemInSession(s.exe, []string{"-system"}, readAppdata())
			if err != nil {
				if err.Error() != lastErr {
					lastErr = err.Error()
					serviceLog("Chưa chạy được TailDesk: %v", err)
				}
				continue
			}
			lastErr = ""
			child, childSess, started = h, sess, time.Now()
			serviceLog("Đã chạy TailDesk quyền hệ thống ở phiên %d", sess)
		}
	}
}

// serviceCommand xử lý các tham số dành cho dịch vụ. Trả về true nếu đã xử lý xong (chương trình nên thoát).
func serviceCommand(arg string) bool {
	exe, _ := os.Executable()
	switch arg {
	case "-service", "--service":
		if err := svc.Run(serviceName, &tdService{exe: exe}); err != nil {
			serviceLog("Lỗi dịch vụ: %v", err)
		}
		return true
	case "-install-service", "--install-service":
		if err := installService(exe); err != nil {
			serviceLog("Cài dịch vụ lỗi: %v", err)
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return true
	case "-remove-service", "--remove-service":
		if err := removeService(); err != nil {
			serviceLog("Gỡ dịch vụ lỗi: %v", err)
			os.Exit(1)
		}
		return true
	}
	return false
}

func installService(exe string) error {
	rememberAppdata() // bộ cài chạy dưới tên người dùng đang cài → ghi nhớ thư mục cấu hình của họ
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	cfg := mgr.Config{StartType: mgr.StartAutomatic, DisplayName: "TailDesk",
		Description: "Giữ TailDesk chạy để điều khiển từ xa được cả màn hình khoá, hộp thoại xin quyền và cửa sổ quyền quản trị."}
	s, err := m.OpenService(serviceName)
	if err == nil { // đã có (cài đè bản mới): cập nhật đường dẫn
		if c, e := s.Config(); e == nil {
			c.BinaryPathName = `"` + exe + `" -service`
			c.StartType, c.DisplayName, c.Description = cfg.StartType, cfg.DisplayName, cfg.Description
			s.UpdateConfig(c)
		}
	} else if s, err = m.CreateService(serviceName, exe, cfg, "-service"); err != nil {
		return err
	}
	defer s.Close()
	s.SetRecoveryActions([]mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: 5 * time.Second}, {Type: mgr.ServiceRestart, Delay: 30 * time.Second}}, 3600)
	if st, e := s.Query(); e == nil && st.State == svc.Running {
		return nil
	}
	if err := s.Start(); err != nil {
		return err
	}
	serviceLog("Đã cài và bật dịch vụ")
	return nil
}

func removeService() error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(serviceName)
	if err != nil {
		return nil // chưa cài
	}
	defer s.Close()
	s.Control(svc.Stop)
	for i := 0; i < 40; i++ {
		if st, e := s.Query(); e != nil || st.State == svc.Stopped {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	serviceLog("Đã gỡ dịch vụ")
	return s.Delete()
}

// serviceState: "" = chưa cài, "running", "stopped".
func serviceState() string {
	h, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return ""
	}
	defer windows.CloseServiceHandle(h)
	name, _ := windows.UTF16PtrFromString(serviceName)
	sh, err := windows.OpenService(h, name, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return ""
	}
	defer windows.CloseServiceHandle(sh)
	var st windows.SERVICE_STATUS
	if windows.QueryServiceStatus(sh, &st) != nil {
		return "stopped"
	}
	if st.CurrentState == windows.SERVICE_RUNNING || st.CurrentState == windows.SERVICE_START_PENDING {
		return "running"
	}
	return "stopped"
}
