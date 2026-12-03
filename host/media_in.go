package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"

	"taildesk/host/internal/platform"
)

// Camera và micro của thiết bị client → camera ảo / micro ảo trên máy host.
// Gói RTP nhận từ WebRTC được chuyển cho FFmpeg giải mã:
//   video → ảnh BGR 1280×720 → camera ảo (softcam)
//   audio → PCM → phát vào "CABLE Input" (VB-CABLE); ứng dụng chọn "CABLE Output" làm micro.

const camW, camH = 1280, 720

func freeUDPPort() (int, error) {
	for i := 0; i < 20; i++ {
		c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			return 0, err
		}
		p := c.LocalAddr().(*net.UDPAddr).Port
		c.Close()
		if p%2 == 0 && p < 65000 { // RTP dùng cổng chẵn, RTCP = cổng + 1
			return p, nil
		}
	}
	return 0, fmt.Errorf("không tìm được cổng trống")
}

func writeSDP(kind string, port int, codec webrtc.RTPCodecParameters) (string, error) {
	enc := strings.TrimPrefix(strings.TrimPrefix(codec.MimeType, "video/"), "audio/")
	rate := fmt.Sprint(codec.ClockRate)
	if kind == "audio" {
		rate += "/2"
	}
	sdp := fmt.Sprintf("v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\ns=TailDesk\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\nm=%s %d RTP/AVP %d\r\na=rtpmap:%d %s/%s\r\n",
		kind, port, codec.PayloadType, codec.PayloadType, enc, rate)
	if codec.SDPFmtpLine != "" {
		sdp += fmt.Sprintf("a=fmtp:%d %s\r\n", codec.PayloadType, codec.SDPFmtpLine)
	}
	f, err := os.CreateTemp("", "taildesk-*.sdp")
	if err != nil {
		return "", err
	}
	defer f.Close()
	_, err = f.WriteString(sdp)
	return f.Name(), err
}

// forwardRTP chuyển gói RTP từ track sang FFmpeg (UDP nội bộ) cho tới khi track kết thúc.
func forwardRTP(ctx context.Context, track *webrtc.TrackRemote, port int) {
	conn, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		return
	}
	defer conn.Close()
	buf := make([]byte, 1600)
	for ctx.Err() == nil {
		n, _, err := track.Read(buf)
		if err != nil {
			return
		}
		conn.Write(buf[:n])
	}
}

func (s *Session) mediaInfo(key, msg string) {
	s.app.logf("%s: %s", key, msg)
	s.send("mediainfo", map[string]string{key: msg})
}

func (s *Session) onRemoteTrack(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	kind := "audio"
	if track.Kind() == webrtc.RTPCodecTypeVideo {
		kind = "video"
	}
	codec := track.Codec()
	s.app.logf("Nhận %s từ %s (%s)", map[string]string{"video": "camera", "audio": "micro"}[kind], s.Caller.Name, codec.MimeType)
	s.mu.Lock()
	if kind == "video" {
		s.min.camTrack, s.min.camSSRC = true, uint32(track.SSRC())
	} else {
		s.min.micTrack = true
	}
	s.mu.Unlock()
	port, err := freeUDPPort()
	if err == nil {
		var sdpPath string
		if sdpPath, err = writeSDP(kind, port, codec); err == nil {
			defer os.Remove(sdpPath)
			s.runIncoming(ctx, kind, track, port, sdpPath)
			return
		}
	}
	s.setMediaErr(kind, "máy tính không chuẩn bị được bộ giải mã: "+err.Error())
}

func (s *Session) runIncoming(ctx context.Context, kind string, track *webrtc.TrackRemote, port int, sdpPath string) {
	// localaddr: FFmpeg chỉ nghe trên 127.0.0.1 → Windows không hỏi "cho phép ffmpeg qua tường lửa?".
	in := []string{"-hide_banner", "-nostdin", "-loglevel", "error", "-protocol_whitelist", "file,udp,rtp",
		"-fflags", "nobuffer", "-flags", "low_delay", "-reorder_queue_size", "0", "-max_delay", "0", "-localaddr", "127.0.0.1", "-i", sdpPath}

	s.pushMedia()
	if kind == "video" {
		go s.requestKeyframes(ctx, track)
		s.runCamera(ctx, track, port, in)
	} else {
		s.runMic(ctx, track, port, in)
	}
}

// requestKeyframes xin khung hình chính để FFmpeg bắt đầu giải mã được ngay.
func (s *Session) requestKeyframes(ctx context.Context, track *webrtc.TrackRemote) {
	for i := 0; i < 8 && ctx.Err() == nil; i++ {
		s.pc.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: uint32(track.SSRC())}})
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
		}
	}
}

func (s *Session) runCamera(ctx context.Context, track *webrtc.TrackRemote, port int, in []string) {
	// Thiết bị bản cũ không gửi lệnh "media": có hình tới nghĩa là muốn dùng camera.
	s.mu.Lock()
	if !s.min.ctl {
		s.min.camWant = true
	}
	s.mu.Unlock()
	if s.camera() == nil {
		s.mu.Lock()
		msg := s.min.camErr
		s.mu.Unlock()
		if msg != "" {
			s.mediaInfo("camera", msg)
		}
	}
	// Hình được đọc khỏi FFmpeg ngay khi có và chỉ giữ KHUNG MỚI NHẤT cho camera ảo. Camera ảo tự giữ nhịp
	// 30 hình/giây; nếu bắt bộ giải mã chờ theo nhịp đó thì hình dồn lại và độ trễ tăng dần theo thời gian.
	const frameSize = camW * camH * 3
	free := make(chan []byte, 3)
	for i := 0; i < cap(free); i++ {
		free <- make([]byte, frameSize)
	}
	latest := make(chan []byte, 1)
	defer close(latest)
	go func() {
		first := true
		for f := range latest {
			if cam := s.camera(); cam != nil {
				cam.Send(f)
				if first {
					first = false
					s.mediaInfo("camera", "ok")
				}
			}
			free <- f
		}
	}()
	// pump đọc ảnh đã giải mã từ FFmpeg cho tới khi nó dừng; trả về số khung hình đã nhận.
	pump := func(out io.Reader) int {
		got := 0
		for {
			frame := <-free
			if _, err := io.ReadFull(out, frame); err != nil {
				free <- frame
				return got
			}
			got++
			s.min.camFrames.Add(1)
			select {
			case latest <- frame:
			default: // camera ảo chưa kịp lấy khung trước → thay bằng khung mới, bỏ khung cũ
				select {
				case old := <-latest:
					free <- old
					s.min.camDropped.Add(1)
				default:
				}
				latest <- frame
			}
		}
	}
	vf := fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease:flags=fast_bilinear,pad=%d:%d:(ow-iw)/2:(oh-ih)/2,format=bgr24", camW, camH, camW, camH)
	if strings.EqualFold(track.Codec().MimeType, webrtc.MimeTypeVP8) {
		s.runCameraVP8(ctx, track, vf, pump)
		<-ctx.Done()
		return
	}
	go forwardRTP(ctx, track, port)
	// Bộ giải mã có thể dừng giữa chừng (mất khung hình chính quá lâu, FFmpeg bản lạ…) → chạy lại, tối đa vài lần.
	for attempt := 0; attempt < 6 && ctx.Err() == nil; attempt++ {
		args := append(append([]string{}, in...), "-vf", vf, "-fps_mode", "passthrough", "-f", "rawvideo", "pipe:1")
		cmd := exec.CommandContext(ctx, s.app.ffmpeg, args...)
		platform.ConfigureCmd(cmd)
		errBuf := &tailBuffer{}
		cmd.Stderr = errBuf
		out, err := cmd.StdoutPipe()
		if err != nil || cmd.Start() != nil {
			s.setMediaErr("video", "không chạy được FFmpeg để giải mã hình từ camera")
			s.mediaInfo("camera", "không chạy được FFmpeg để giải mã camera")
			break
		}
		platform.AttachKillJob(cmd.Process.Pid)
		got := pump(out)
		cmd.Wait()
		if ctx.Err() != nil {
			return
		}
		msg := errBuf.String()
		if strings.Contains(msg, "localaddr") { // FFmpeg quá cũ, chưa có tuỳ chọn này → bỏ đi và thử lại
			in = dropOption(in, "-localaddr")
			continue
		}
		s.app.logf("Bộ giải mã hình camera dừng sau %d khung hình (%s) – chạy lại", got, msg)
		if got > 0 {
			attempt = 0 // đã từng chạy tốt → không tính vào số lần thử
		} else if attempt >= 2 {
			s.setMediaErr("video", "máy tính không giải mã được hình từ camera: "+msg)
		}
		s.pc.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: uint32(track.SSRC())}})
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
	<-ctx.Done()
}

// dropOption bỏ một tuỳ chọn kèm giá trị của nó khỏi dòng lệnh.
func dropOption(args []string, name string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		if args[i] == name {
			i++
			continue
		}
		out = append(out, args[i])
	}
	return out
}

// camera trả về camera ảo để đẩy hình vào; nil nếu thiết bị đang không muốn dùng camera hoặc không tạo được.
// Camera ảo chỉ được tạo một lần cho mỗi lần bật: lỗi được ghi lại và báo về thiết bị, không thử lại ở mỗi khung hình.
func (s *Session) camera() *platform.VirtualCamera {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.min.camWant || s.ctx.Err() != nil {
		return nil
	}
	if s.cam != nil || s.min.camErr != "" {
		return s.cam
	}
	s.app.mu.Lock()
	if o := s.app.camOwner; o != nil && o != s && o.ctx.Err() == nil {
		s.app.mu.Unlock()
		s.min.camErr = "Camera ảo đang được thiết bị khác dùng. Tắt camera ở thiết bị kia trước."
		return nil
	}
	s.app.camOwner = s
	s.app.mu.Unlock()
	cam, err := platform.NewVirtualCamera(camW, camH, 30)
	if err != nil {
		s.app.mu.Lock()
		if s.app.camOwner == s {
			s.app.camOwner = nil
		}
		s.app.mu.Unlock()
		s.min.camErr = err.Error()
		s.app.logf("Camera ảo: %v", err)
		return nil
	}
	s.cam, s.min.camNote = cam, cam.Note
	if cam.Note != "" {
		s.app.logf("Camera ảo: %s", cam.Note)
	}
	s.app.logf("Camera ảo “DirectShow Softcam” đã bật cho %s", s.Caller.Name)
	return cam
}

// tailBuffer giữ dòng cuối FFmpeg in ra, để báo lý do khi bộ giải mã dừng.
type tailBuffer struct{ b atomic.Value }

func (t *tailBuffer) Write(p []byte) (int, error) {
	if line := strings.TrimSpace(string(p)); line != "" {
		if i := strings.LastIndexByte(line, '\n'); i >= 0 {
			line = line[i+1:]
		}
		if len(line) > 200 {
			line = line[:200]
		}
		t.b.Store(line)
	}
	return len(p), nil
}
func (t *tailBuffer) String() string { v, _ := t.b.Load().(string); return v }

type countReader struct {
	r io.Reader
	n *atomic.Int64
}

func (c countReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	return n, err
}

func (s *Session) runMic(ctx context.Context, track *webrtc.TrackRemote, port int, in []string) {
	s.mu.Lock()
	if !s.min.ctl {
		s.min.micWant = true
	}
	s.mu.Unlock()
	go forwardRTP(ctx, track, port)
	for attempt := 0; attempt < 4 && ctx.Err() == nil; attempt++ {
		errBuf := &tailBuffer{}
		start := time.Now()
		err := platform.PlayToDevice(ctx, platform.VirtualMicNames, func(f platform.AudioFormat, dev string) (io.Reader, error) {
			args := append(append([]string{}, in...), "-f", f.FFmpegFormat(), "-ar", fmt.Sprint(f.SampleRate), "-ac", fmt.Sprint(f.Channels), "-flush_packets", "1", "pipe:1")
			cmd := exec.CommandContext(ctx, s.app.ffmpeg, args...)
			platform.ConfigureCmd(cmd)
			cmd.Stderr = errBuf
			out, err := cmd.StdoutPipe()
			if err != nil {
				return nil, err
			}
			if err := cmd.Start(); err != nil {
				return nil, err
			}
			platform.AttachKillJob(cmd.Process.Pid)
			go cmd.Wait()
			s.mu.Lock()
			s.min.micDev = dev
			s.mu.Unlock()
			s.mediaInfo("mic", "ok:"+dev)
			s.pushMedia()
			return countReader{out, &s.min.micBytes}, nil
		})
		if ctx.Err() != nil {
			return
		}
		msg := errBuf.String()
		if strings.Contains(msg, "localaddr") {
			in = dropOption(in, "-localaddr")
			continue
		}
		if err != nil { // không có micro ảo, hoặc Windows không cho phát vào nó
			msg := err.Error()
			if !platform.HasVirtualMic() {
				msg = noVirtualMic
			}
			s.setMediaErr("audio", msg)
			s.mediaInfo("mic", msg)
			break
		}
		s.app.logf("Bộ giải mã tiếng micro dừng (%s) – chạy lại", msg)
		if time.Since(start) > 20*time.Second {
			attempt = 0
		} else if attempt >= 2 {
			s.setMediaErr("audio", "máy tính không giải mã được tiếng từ micro: "+msg)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
	<-ctx.Done()
}

// ---------- Trạng thái camera/micro của thiết bị trong phiên ----------

const noVirtualMic = "máy tính chưa cài micro ảo (VB-CABLE) – chạy lại bộ cài TailDesk trên máy tính và chọn mục “Micro ảo”"

type mediaIn struct {
	ctl        bool // thiết bị có gửi lệnh "media" (từ bản 1.2.5) → bật/tắt theo lệnh
	camWant    bool
	micWant    bool
	micDefault bool // muốn micro ảo thành micro mặc định của Windows trong lúc dùng
	camTrack   bool // đã có dữ liệu từ thiết bị
	micTrack   bool
	camSSRC    uint32
	camErr     string
	camNote    string
	micErr     string
	micDev     string
	micDefName string // micro ảo đang là mặc định (rỗng = không đổi)
	micDefErr  string
	camSince   time.Time
	micSince   time.Time
	camFrames  atomic.Int64
	camDropped atomic.Int64 // khung hình bỏ bớt để không dồn trễ
	camLost    atomic.Int64 // số lần mất gói không phục hồi được (phải xin khung hình chính mới)
	micBytes   atomic.Int64
	lastFrames int64
	lastBytes  int64
	lastAt     time.Time
	sendMu     sync.Mutex
}

func (s *Session) setMediaErr(kind, msg string) {
	s.app.logf("%s của %s: %s", map[string]string{"video": "Camera", "audio": "Micro"}[kind], s.Caller.Name, msg)
	s.mu.Lock()
	if kind == "video" {
		s.min.camErr = msg
	} else {
		s.min.micErr = msg
	}
	s.mu.Unlock()
	s.pushMedia()
}

// setMedia: thiết bị báo đang bật/tắt camera, micro (lệnh "media").
func (s *Session) setMedia(cam, mic, micDefault bool) {
	s.mu.Lock()
	m := &s.min
	m.ctl = true
	camOn, camOff := cam && !m.camWant, !cam && m.camWant
	micChanged := mic != m.micWant || micDefault != m.micDefault
	m.camWant, m.micWant, m.micDefault = cam, mic, micDefault
	var oldCam *platform.VirtualCamera
	if camOn {
		m.camErr, m.camSince = "", time.Now() // bật lại → thử tạo camera ảo lại từ đầu
	}
	if camOff {
		oldCam, s.cam = s.cam, nil
		m.camErr, m.camNote = "", ""
	}
	if mic && micChanged {
		m.micSince = time.Now()
		if !m.micTrack {
			m.micErr = ""
		}
	}
	ssrc := m.camSSRC
	s.mu.Unlock()

	if oldCam != nil {
		oldCam.Close() // ứng dụng đang mở camera sẽ thấy hình tối lại thay vì đứng hình
		s.app.logf("Camera ảo đã tắt (%s)", s.Caller.Name)
	}
	if camOn {
		s.camera()
		if ssrc != 0 { // xin khung hình chính để hình lên ngay khi bật lại
			s.pc.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: ssrc}})
		}
	}
	if micChanged {
		name, errMsg := "", ""
		switch {
		case !mic || !micDefault:
			s.app.restoreMic(s)
		case !platform.HasVirtualMic():
			// lỗi "chưa cài micro ảo" được báo ở mục micro, không lặp lại ở đây
		default:
			var err error
			if name, err = s.app.useClientMic(s); err != nil {
				errMsg = err.Error()
			}
		}
		s.mu.Lock()
		m.micDefName, m.micDefErr = name, errMsg
		if mic && !platform.HasVirtualMic() {
			m.micErr = noVirtualMic
		}
		s.mu.Unlock()
	}
	s.pushMedia()
}

// mediaStatus là ảnh chụp trạng thái gửi cho thiết bị (hiện trong menu "Âm thanh & camera").
func (s *Session) mediaStatus() map[string]any {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	m := &s.min
	frames, bytes := m.camFrames.Load(), m.micBytes.Load()
	fps, micFlow := 0.0, false
	if dt := now.Sub(m.lastAt).Seconds(); !m.lastAt.IsZero() && dt > 0.2 {
		fps = float64(frames-m.lastFrames) / dt
		micFlow = bytes > m.lastBytes
		m.lastFrames, m.lastBytes, m.lastAt = frames, bytes, now
	} else if m.lastAt.IsZero() {
		m.lastFrames, m.lastBytes, m.lastAt = frames, bytes, now
	}
	return map[string]any{
		"cam": map[string]any{
			"on": m.camWant, "installed": platform.VirtualCameraInstalled(), "track": m.camTrack, "fps": fps,
			"inUse": s.cam != nil && s.cam.InUse(), "err": m.camErr, "note": m.camNote,
			"waited": waited(m.camWant, m.camSince, now),
		},
		"mic": map[string]any{
			"on": m.micWant, "installed": platform.HasVirtualMic(), "track": m.micTrack, "flow": micFlow,
			"dev": m.micDev, "default": m.micDefName, "defaultErr": m.micDefErr, "err": m.micErr,
			"waited": waited(m.micWant, m.micSince, now),
		},
	}
}

func waited(on bool, since, now time.Time) float64 {
	if !on || since.IsZero() {
		return 0
	}
	return now.Sub(since).Seconds()
}

// pushMedia chụp trạng thái và gửi trong cùng một khoá, để tin gửi sau luôn mới hơn tin gửi trước.
func (s *Session) pushMedia() {
	s.min.sendMu.Lock()
	defer s.min.sendMu.Unlock()
	s.send("media", s.mediaStatus())
}

// mediaLoop gửi trạng thái mỗi giây khi camera hoặc micro của thiết bị đang bật.
func (s *Session) mediaLoop() {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
		}
		s.mu.Lock()
		active := s.min.camWant || s.min.micWant
		s.mu.Unlock()
		if active {
			s.pushMedia()
		}
	}
}

// ---------- Micro mặc định của Windows ----------

func micRestoreFile() string { return filepath.Join(configDir(), "restore-mic.json") }

// useClientMic đặt micro ảo làm micro mặc định cho phiên này; nhớ micro cũ (cả ra file, phòng khi
// TailDesk bị tắt đột ngột) để trả lại sau.
func (a *App) useClientMic(s *Session) (string, error) {
	a.micMu.Lock()
	defer a.micMu.Unlock()
	prev, name, err := platform.UseVirtualMicAsDefault()
	if err != nil {
		return "", err
	}
	if prev != nil && a.micPrev == nil {
		a.micPrev = prev
		if b, err := json.Marshal(prev); err == nil {
			os.WriteFile(micRestoreFile(), b, 0o600)
		}
		a.logf("Micro mặc định của Windows tạm chuyển sang “%s” (micro của %s)", name, s.Caller.Name)
	}
	a.micOwner = s
	return name, nil
}

// restoreMic trả lại micro mặc định. s == nil: trả lại bất kể phiên nào đang giữ (khi thoát).
func (a *App) restoreMic(s *Session) {
	a.micMu.Lock()
	defer a.micMu.Unlock()
	if s != nil && a.micOwner != s {
		return
	}
	a.micOwner = nil
	if a.micPrev == nil {
		return
	}
	if err := platform.RestoreDefaultMic(a.micPrev); err != nil {
		a.logf("Không trả lại được micro mặc định: %v", err)
		return
	}
	a.micPrev = nil
	os.Remove(micRestoreFile())
	a.logf("Đã trả lại micro mặc định của Windows")
}

// restoreMicAfterCrash: lần chạy trước bị tắt đột ngột khi đang mượn micro mặc định → trả lại ngay khi khởi động.
func (a *App) restoreMicAfterCrash() {
	b, err := os.ReadFile(micRestoreFile())
	if err != nil {
		return
	}
	var prev platform.DefaultMic
	if json.Unmarshal(b, &prev) == nil {
		a.micMu.Lock()
		a.micPrev = &prev
		a.micMu.Unlock()
		a.restoreMic(nil)
	} else {
		os.Remove(micRestoreFile())
	}
}

// renegotiate xử lý offer mới từ client (khi bật camera/micro giữa phiên).
func (s *Session) renegotiate(sdp string) {
	if err := s.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: sdp}); err != nil {
		s.mediaInfo("camera", "lỗi thương lượng: "+err.Error())
		return
	}
	ans, err := s.pc.CreateAnswer(nil)
	if err != nil {
		return
	}
	gather := webrtc.GatheringCompletePromise(s.pc)
	if err := s.pc.SetLocalDescription(ans); err != nil {
		return
	}
	select {
	case <-gather:
	case <-time.After(2 * time.Second):
	}
	s.send("answer", s.pc.LocalDescription().SDP)
}

// mediaCaps cho client biết host có sẵn tay cầm/camera/micro ảo hay chưa.
func mediaCaps() map[string]bool {
	exe, _ := os.Executable()
	_, err := os.Stat(filepath.Join(filepath.Dir(exe), "ViGEmClient.dll"))
	return map[string]bool{
		"gamepad":    err == nil,
		"virtualCam": platform.VirtualCameraInstalled(),
		"virtualMic": platform.HasVirtualMic(),
		"rel1":       true,                      // chuột khoá: di chuyển 1:1 khi con trỏ đang hiện → thiết bị vẽ trước được con trỏ
		"abr":        true,                      // nhận báo cáo mạng ("net") và tự chỉnh bitrate
		"fast":       true,                      // nhận lệnh di chuột trên kênh "fast" (không chờ gửi lại gói mất)
		"mediaMenu":  true,                      // hiểu lệnh "media" và báo trạng thái camera/micro
		"focus":      platform.FocusSupported(), // báo chính xác khi đang ở ô nhập chữ (lệnh "kbd")
	}
}
