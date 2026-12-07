package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"

	"taildesk/host/internal/platform"
)

// Session là một phiên điều khiển từ xa đang hoạt động.
type Session struct {
	app      *App
	ID       string
	Caller   Caller
	Started  time.Time
	settings StreamSettings

	pc    *webrtc.PeerConnection
	video *webrtc.TrackLocalStaticRTP
	audio *webrtc.TrackLocalStaticRTP
	vpipe *MediaPipe
	apipe *MediaPipe
	inj   *platform.Injector

	ctx    context.Context
	cancel context.CancelFunc

	videoMu     sync.Mutex // chỉ một lần khởi động encoder tại một thời điểm
	mu          sync.Mutex
	dc          *webrtc.DataChannel
	monitors    []platform.Monitor
	mon         platform.Monitor
	encoder     string
	inputs      atomic.Int64
	touchWarned atomic.Bool
	frames      atomic.Int64
	bytes       atomic.Int64
	lastIDR     time.Time
	sentShapes  map[uintptr]bool
	openOnce    sync.Once
	closeOnce   sync.Once
	vdisplay    *platform.VirtualDisplay // màn hình phụ ảo của phiên này (rút khi ngắt kết nối)
	displayMsg  string
	onlyMode    bool // phiên này đã tắt màn hình vật lý (chế độ chỉ dùng màn hình ảo)
	startOnce   sync.Once
	opened      chan struct{} // đóng khi kênh điều khiển đã mở
	videoUp     atomic.Bool   // encoder đã chạy được ít nhất một lần
	vsender     *webrtc.RTPSender
	playoutID   atomic.Int32 // ID phần mở rộng RTP playout-delay đã thoả thuận (0 = không dùng)
	cam         *platform.VirtualCamera
	min         mediaIn      // camera/micro của thiết bị (media_in.go)
	focusWatch  atomic.Bool  // thiết bị muốn biết khi nào đang ở ô nhập chữ (để tự hiện bàn phím ảo)
	focus       atomic.Value // platform.FocusField mới nhất
	relMu       sync.Mutex   // vị trí con trỏ đang theo dõi khi chuột bị khoá (moveRel)
	relX, relY  int
	relAt       time.Time
	relVisible  bool
	curHidden   atomic.Bool // con trỏ Windows đang ẩn (cursorLoop cập nhật)
	abr         abrState    // tự chỉnh bitrate theo mạng (abr.go); dùng dưới s.mu
	path, relay string      // loại đường truyền tới thiết bị (netpath.go)
	fastSeq     float64     // số thứ tự lệnh di chuột mới nhất đã nhận trên kênh nhanh
	shaper      *testShaper // chỉ có khi chạy thử: giả lập đường truyền hẹp
	vp9         *vp9Fixer   // sửa cờ khung chính/phụ thuộc trong gói VP9 của FFmpeg
	files       *fileXfer   // kênh truyền file (files.go)
	crd         atomic.Bool // đang mã hoá kiểu Chrome Remote Desktop (CPU, không khung chính định kỳ)
	lastClip    clipText    // chữ gần nhất đã đồng bộ giữa hai bên (tránh gửi qua gửi lại)
	pads        *platform.Gamepads
	padErr      bool
	stats       SessionStats
}

// SessionStats được hiển thị trong bảng điều khiển của host.
type SessionStats struct {
	FPS     float64 `json:"fps"`
	Kbps    float64 `json:"kbps"`
	RTTms   float64 `json:"rttMs"`
	Loss    float64 `json:"loss"`
	Encoder string  `json:"encoder"`
	Codec   string  `json:"codec"`
	Width   int     `json:"width"`
	Height  int     `json:"height"`
	Monitor int     `json:"monitor"`
	Inputs  int64   `json:"inputs"` // số lệnh điều khiển máy tính đã nhận trong phiên (để tìm lỗi nhập liệu)
}

var errNoCodec = errors.New("không có codec chung giữa máy host và thiết bị này")

func h264Fmtps() []string {
	return []string{
		"level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=640c1f",
		"level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=64001f",
		"level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
		"level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=4d001f",
	}
}

// stunServers: máy chủ chỉ dùng để mỗi bên biết địa chỉ Internet công khai của mình (không chuyển tiếp dữ liệu).
var stunServers = []string{"stun:stun.cloudflare.com:3478", "stun:stun.l.google.com:19302"}

// newAPI: direct = phiên thử đường truyền trực tiếp qua Internet → không dùng địa chỉ Tailscale, thêm địa chỉ công khai.
func (a *App) newAPI(codec string, direct, c444 bool) (*webrtc.API, error) {
	m := &webrtc.MediaEngine{}
	fb := []webrtc.RTCPFeedback{{Type: "nack"}, {Type: "nack", Parameter: "pli"}, {Type: "ccm", Parameter: "fir"}, {Type: "goog-remb"}, {Type: "transport-cc"}}
	pt := webrtc.PayloadType(96)
	reg := func(mime, fmtp string) error {
		err := m.RegisterCodec(webrtc.RTPCodecParameters{
			RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: mime, ClockRate: 90000, SDPFmtpLine: fmtp, RTCPFeedback: fb},
			PayloadType:        pt,
		}, webrtc.RTPCodecTypeVideo)
		pt++
		return err
	}
	switch codec {
	case "h264":
		for _, f := range h264Fmtps() {
			if err := reg(webrtc.MimeTypeH264, f); err != nil {
				return nil, err
			}
		}
	case "h265":
		if err := reg("video/H265", ""); err != nil {
			return nil, err
		}
	case "av1":
		fmtp := ""
		if c444 { // AV1 High (profile 1): hình 4:4:4
			fmtp = "level-idx=5;profile=1;tier=0"
		}
		if err := reg("video/AV1", fmtp); err != nil {
			return nil, err
		}
	case "vp9":
		fmtp := "profile-id=0"
		if c444 {
			fmtp = "profile-id=1"
		}
		if err := reg(webrtc.MimeTypeVP9, fmtp); err != nil {
			return nil, err
		}
	case "vp8":
		if err := reg(webrtc.MimeTypeVP8, ""); err != nil {
			return nil, err
		}
	}
	// VP8 để nhận camera từ thiết bị client (trình duyệt nào cũng mã hoá được VP8).
	// Client đưa VP8 vào ngay lời đề nghị đầu tiên nên không cần thương lượng lại khi bật camera.
	if codec != "vp8" {
		m.RegisterCodec(webrtc.RTPCodecParameters{
			RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeVP8, ClockRate: 90000, RTCPFeedback: fb},
			PayloadType:        120,
		}, webrtc.RTPCodecTypeVideo)
	}
	if err := m.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2, SDPFmtpLine: "minptime=10;useinbandfec=1;stereo=1;sprop-stereo=1"},
		PayloadType:        111,
	}, webrtc.RTPCodecTypeAudio); err != nil {
		return nil, err
	}
	// playout-delay = 0: trình duyệt hiển thị khung hình ngay khi giải mã xong, không tự tăng bộ đệm.
	m.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: playoutDelayURI}, webrtc.RTPCodecTypeVideo)
	ir := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(m, ir); err != nil {
		return nil, err
	}
	se := webrtc.SettingEngine{}
	cfg := a.cfg.Get()
	if direct {
		se.SetIPFilter(func(ip net.IP) bool { return !ip.IsLoopback() && !isTailscaleIP(ip) && !ip.IsLinkLocalUnicast() })
		se.SetSTUNGatherTimeout(2500 * time.Millisecond)
	} else {
		se.SetIPFilter(func(ip net.IP) bool { return iceIPAllowed(cfg, ip) })
	}
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4, webrtc.NetworkTypeUDP6})
	// Thiết bị mất hẳn (tắt app, mất mạng) → kết thúc phiên sau khoảng 15 giây thay vì 30 giây,
	// để màn hình ảo, tay cầm ảo… được gỡ sớm.
	se.SetICETimeouts(5*time.Second, 15*time.Second, time.Second)
	if a.udpMux != nil {
		se.SetICEUDPMux(a.udpMux)
	}
	return webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithInterceptorRegistry(ir), webrtc.WithSettingEngine(se)), nil
}

// chooseCodec chọn codec đầu tiên trong danh sách client mà host có encoder.
func chooseCodec(clientPref []string, encs []Encoder) string {
	have := map[string]bool{}
	for _, c := range codecsAvailable(encs) {
		have[c] = true
	}
	for _, c := range clientPref {
		if have[c] {
			return c
		}
	}
	return ""
}

// StartSession tạo phiên WebRTC từ offer của client, trả về answer.
func (a *App) StartSession(caller Caller, offer webrtc.SessionDescription, s StreamSettings) (*Session, *webrtc.SessionDescription, error) {
	cfg := a.cfg.Get()
	s.normalize(cfg)
	encs := a.Encoders()
	s.Codec = chooseCodec(s.Codecs, encs)
	if s.Codec == "" {
		return nil, nil, errNoCodec
	}
	monitors, err := platform.ListMonitors()
	// Vừa ngắt một phiên "chỉ dùng màn hình ảo" xong (màn hình thật còn đang tắt, màn hình ảo đã rút) mà kết nối lại ngay:
	// danh sách màn hình tạm rỗng. Bật lại màn hình thật và chờ thay vì báo lỗi.
	for try := 0; err == nil && len(monitors) == 0 && try < 8; try++ {
		if try == 1 {
			a.restoreDisplaysNow()
		}
		time.Sleep(500 * time.Millisecond)
		monitors, err = platform.ListMonitors()
	}
	if err == nil && len(monitors) == 0 {
		err = errors.New("Windows chưa báo màn hình nào đang bật – thử lại sau vài giây")
	}
	if err != nil {
		return nil, nil, err
	}
	if s.Monitor < 0 || s.Monitor >= len(monitors) {
		s.Monitor = 0
		for i, m := range monitors {
			if m.Primary {
				s.Monitor = i
			}
		}
	}
	// Đường truyền trực tiếp: việc bắt tay (xác thực, trao đổi khoá) vẫn đi trong Tailscale; chỉ hình/tiếng/điều khiển –
	// vốn đã được mã hoá đầu-cuối bằng khoá vừa trao đổi – đi thẳng giữa hai máy qua Internet.
	direct := s.Direct && !cfg.NoDirect && (isTailscaleIP(net.ParseIP(caller.IP)) || testMode && os.Getenv("TAILDESK_TEST_PATH") == "ts-relay")
	if direct && testMode && os.Getenv("TAILDESK_TEST_DIRECT") == "fail" {
		return nil, nil, errors.New("direct: (thử) không lấy được địa chỉ công khai")
	}
	// Kiểu Chrome Remote Desktop (mã hoá CPU) và 4:4:4 được quyết định ngay lúc bắt tay.
	plan := encoderPlan(encs, s.Codec, monitors[s.Monitor], s.Soft)
	crd := len(plan) > 0 && crdStyle(plan[0])
	s.c444 = crd && s.ColorAccurate && (s.Codec == "av1" || s.Codec == "vp9") && slicesContains(s.Chroma444, s.Codec)
	api, err := a.newAPI(s.Codec, direct, s.c444)
	if err != nil {
		return nil, nil, err
	}
	pcCfg := webrtc.Configuration{}
	if direct {
		pcCfg.ICEServers = []webrtc.ICEServer{{URLs: stunServers}}
	}
	pc, err := api.NewPeerConnection(pcCfg)
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	sess := &Session{
		app: a, ID: randomHex(6), Caller: caller, Started: time.Now(), settings: s,
		pc: pc, inj: platform.NewInjector(), ctx: ctx, cancel: cancel,
		monitors: monitors, mon: monitors[s.Monitor], sentShapes: map[uintptr]bool{},
		opened: make(chan struct{}),
	}
	sess.crd.Store(crd)
	sess.path, sess.relay = netPath(net.ParseIP(caller.IP))
	if direct {
		sess.path = "direct"
		a.logf("Phiên %s: thử đường truyền trực tiếp qua Internet (Tailscale tới thiết bị này đang đi vòng qua máy chủ trung chuyển %s)", sess.ID, sess.relay)
	}
	if s.ABR {
		sess.abr = newABR(s.Kbps, sess.path)
	}
	if testMode {
		sess.shaper = newTestShaper(func(p *rtp.Packet) { sess.video.WriteRTP(p) })
	}
	if s.Codec == "vp9" {
		sess.vp9 = &vp9Fixer{}
	}
	fail := func(err error) (*Session, *webrtc.SessionDescription, error) {
		sess.Close("lỗi khởi tạo")
		return nil, nil, err
	}
	if s.Display == "extend" || s.Display == "only" {
		sess.addVirtualDisplay(s.Display == "only")
	}

	mime := map[string]string{"h264": webrtc.MimeTypeH264, "h265": "video/H265", "av1": "video/AV1", "vp9": webrtc.MimeTypeVP9, "vp8": webrtc.MimeTypeVP8}[s.Codec]
	sess.video, err = webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: mime, ClockRate: 90000}, "video", "taildesk-video")
	if err != nil {
		return fail(err)
	}
	vsender, err := pc.AddTrack(sess.video)
	if err != nil {
		return fail(err)
	}
	sess.vsender = vsender
	go sess.readRTCP(vsender)

	if s.Audio {
		sess.audio, err = webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}, "audio", "taildesk-audio")
		if err != nil {
			return fail(err)
		}
		asender, err := pc.AddTrack(sess.audio)
		if err != nil {
			return fail(err)
		}
		go func() {
			buf := make([]byte, 1500)
			for {
				if _, _, err := asender.Read(buf); err != nil {
					return
				}
			}
		}()
	}

	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		// Kênh "fast": chỉ chở lệnh di chuột, không thứ tự và không gửi lại. Mất một gói thì lệnh kế tiếp thay thế ngay,
		// thay vì cả kênh điều khiển phải đứng chờ gói đó được gửi lại (kéo trễ chuột lên hàng trăm ms khi mạng rớt gói).
		if dc.Label() == "fast" {
			dc.OnMessage(func(m webrtc.DataChannelMessage) { sess.handle(m.Data) })
			return
		}
		if dc.Label() == "file" {
			sess.attachFileChannel(dc)
			return
		}
		if dc.Label() != "input" {
			return
		}
		sess.mu.Lock()
		sess.dc = dc
		sess.mu.Unlock()
		dc.OnOpen(func() { sess.onOpen() })
		dc.OnMessage(func(m webrtc.DataChannelMessage) { sess.handle(m.Data) })
		dc.OnClose(func() { sess.Close("Thiết bị đã ngắt kết nối") })
		if dc.ReadyState() == webrtc.DataChannelStateOpen { // kênh đã mở sẵn → không chờ sự kiện OnOpen
			go sess.onOpen()
		}
	})
	pc.OnTrack(func(t *webrtc.TrackRemote, r *webrtc.RTPReceiver) { go sess.onRemoteTrack(t, r) })
	pc.OnICEConnectionStateChange(func(st webrtc.ICEConnectionState) {
		a.logf("Phiên %s ICE: %s", sess.ID, st.String())
		switch st {
		case webrtc.ICEConnectionStateConnected:
			if sel, err := pc.SCTP().Transport().ICETransport().GetSelectedCandidatePair(); err == nil && sel != nil && sel.Local != nil && sel.Remote != nil {
				a.logf("Phiên %s đường truyền: máy host %s:%d ↔ thiết bị %s:%d (%s)", sess.ID, sel.Local.Address, sel.Local.Port, sel.Remote.Address, sel.Remote.Port, sel.Remote.Typ.String())
			}
		case webrtc.ICEConnectionStateFailed:
			a.logf("Phiên %s: ICE thất bại – %s", sess.ID, iceSummary(offer.SDP, pc.LocalDescription().SDP))
		}
	})
	pc.OnConnectionStateChange(func(st webrtc.PeerConnectionState) {
		a.logf("Phiên %s (%s): %s", sess.ID, caller.Name, st.String())
		switch st {
		case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
			sess.Close("mất kết nối")
		case webrtc.PeerConnectionStateDisconnected:
			sess.inj.ReleaseAll()
		case webrtc.PeerConnectionStateConnected:
			sess.updatePlayoutID()
			// Chỉ bật encoder khi đường truyền đã thông: khung hình chính đầu tiên tới được thiết bị ngay,
			// không phải chờ khung hình chính kế tiếp (tới 4 giây) như trước.
			sess.startOnce.Do(func() { go sess.firstStart() })
		}
	})

	if err := pc.SetRemoteDescription(offer); err != nil {
		return fail(err)
	}
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		return fail(err)
	}
	gather := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(answer); err != nil {
		return fail(err)
	}
	select {
	case <-gather:
	case <-time.After(3 * time.Second):
	}
	// Không có địa chỉ nào để thiết bị gửi tới thì kết nối chắc chắn thất bại sau 15 giây: báo ngay nguyên nhân.
	if !strings.Contains(pc.LocalDescription().SDP, "a=candidate:") {
		if direct {
			return fail(errors.New("direct: máy host không lấy được địa chỉ Internet công khai"))
		}
		a.logf("Phiên %s: máy host không có địa chỉ mạng hợp lệ (LAN %v, Tailscale %v) – kiểm tra mạng/Tailscale trên máy host", sess.ID, cfg.AllowLAN, cfg.AllowTailscale)
		return fail(errors.New("Máy host chưa có địa chỉ mạng hợp lệ (LAN/Tailscale chưa sẵn sàng). Kiểm tra mạng hoặc Tailscale trên máy host rồi thử lại."))
	}

	a.logf("Phiên %s (%s): %s", sess.ID, caller.Name, iceSummary(offer.SDP, pc.LocalDescription().SDP))
	if a.udpErr != "" {
		a.logf("Phiên %s: cảnh báo – cổng UDP %d không mở được (%s)", sess.ID, cfg.UDPPort, a.udpErr)
	}

	// Khởi động bộ chụp/mã hoá hình.
	sess.vpipe, err = newMediaPipe("Video", a.ffmpeg, 1500, 90000, func(p *rtp.Packet) {
		if p.Marker {
			sess.frames.Add(1)
		}
		sess.bytes.Add(int64(len(p.Payload) + 12))
		if id := sess.playoutID.Load(); id > 0 && id < 15 {
			p.SetExtension(uint8(id), []byte{0, 0, 0}) // min = max = 0 ms
		}
		if sess.vp9 != nil {
			sess.vp9.fix(p)
		}
		if sess.shaper != nil {
			sess.shaper.push(p)
			return
		}
		sess.video.WriteRTP(p)
	}, a.logf)
	if err != nil {
		return fail(err)
	}
	sess.vpipe.onDesk = true
	if len(videoPlan(encs, s, sess.mon)) == 0 {
		return fail(errors.New("không có bộ mã hoá video phù hợp cho màn hình này"))
	}
	if s.Audio {
		sess.apipe, err = newMediaPipe("Audio", a.ffmpeg, 480, 48000, func(p *rtp.Packet) { sess.audio.WriteRTP(p) }, a.logf)
		if err == nil {
			akbps := 128
			if sess.path != "lan" && sess.path != "ts-direct" { // đường truyền hẹp (đi vòng/chưa rõ): dành băng thông cho hình
				akbps = 72
			}
			go runAudio(ctx, sess.apipe, akbps, a.logf)
		}
	}
	sess.applyAudioOut()
	go sess.statsLoop()
	go sess.watchdog()
	go sess.mediaLoop()
	go sess.focusLoop()
	return sess, pc.LocalDescription(), nil
}

// effective: cài đặt thực dùng cho encoder = cài đặt người dùng chọn, với bitrate do bộ tự chỉnh quyết định. Bitrate thấp
// thì giảm thêm khung hình/giây và độ phân giải: mỗi khung hình được nhiều bit hơn nên vẫn rõ thay vì vỡ khối.
// Gọi khi đang giữ s.mu.
func (s *Session) effective() StreamSettings {
	set := s.settings
	if !s.abr.on || s.abr.target <= 0 {
		return set
	}
	set.Kbps = min(set.Kbps, s.abr.target)
	set.exact = true
	if s.crd.Load() {
		// Như Chrome Remote Desktop: giữ nguyên độ phân giải và số khung hình, chỉ đổi bitrate (encoder tự tăng lượng tử
		// hoá tới 50 khi thiếu bit). VP8 có mức sàn 2500 kbps cho mỗi megapixel.
		if set.Codec == "vp8" {
			w, h, _ := targetSize(s.mon, s.settings)
			set.Kbps = max(set.Kbps, min(s.settings.Kbps, 2500*w*h/1_000_000))
		}
		return set
	}
	if set.Kbps < 2500 && set.FPS > 30 {
		set.FPS = 30
	}
	capH := 0
	switch {
	case set.Kbps < 1500:
		capH = 720
	case set.Kbps < 4000:
		capH = 1080
	case set.Kbps < 8000:
		capH = 1440
	}
	if capH > 0 && (set.MaxH == 0 || set.MaxH > capH) {
		set.MaxW, set.MaxH = capH*4, capH
	}
	if set.Kbps <= 10000 {
		set.Smooth = true
	}
	return set
}

func (s *Session) startVideo() error {
	s.videoMu.Lock()
	defer s.videoMu.Unlock()
	if s.ctx.Err() != nil {
		return s.ctx.Err()
	}
	s.mu.Lock()
	mon, set := s.mon, s.effective()
	s.mu.Unlock()
	var lastErr error
	plan := videoPlan(s.app.Encoders(), set, mon)
	key := func(att videoAttempt) string { return fmt.Sprintf("%s|gpu%d|%s", att, mon.Adapter, set.Codec) }
	// Lượt 1 bỏ qua những cách đã biết là không chạy trên máy này (đổi màn hình/chất lượng nhanh hơn);
	// lượt 2 thử lại tất cả, phòng khi lần trước chỉ hỏng tạm thời.
	for pass := 0; pass < 2; pass++ {
		var failed []string
		for _, att := range plan {
			if (pass == 0) == s.app.attemptBad(key(att)) {
				continue
			}
			args := buildVideoArgs(att, mon, set, s.vpipe.Port())
			err := s.vpipe.Start(args, nil, 6*time.Second)
			// Windows tạm không cho chụp màn hình (đang ở màn hình khoá, hộp thoại xin quyền UAC, hoặc đang đổi
			// chế độ hiển thị). Đây không phải lỗi của bộ mã hoá: chờ rồi thử lại đúng cách này, không đánh dấu hỏng.
			for tries := 0; err != nil && captureBlocked(err) && s.ctx.Err() == nil; tries++ {
				if tries == 0 {
					s.app.logf("Video: Windows tạm chưa cho chụp màn hình (màn hình khoá, hộp thoại UAC hoặc đang đổi chế độ hiển thị) – chờ và thử lại")
					note := "Máy tính đang ở màn hình khoá hoặc hộp thoại xin quyền nên chưa lấy được hình. Đang thử lại…"
					if !platform.IsSystem() {
						note = "Máy tính đang ở màn hình khoá hoặc hộp thoại xin quyền. Muốn thấy và điều khiển được màn hình này, chạy lại bộ cài TailDesk trên máy tính và chọn mục “Dịch vụ TailDesk”."
					}
					s.send("mediainfo", map[string]string{"note": note})
				}
				if tries >= 40 { // ~30 giây
					return errors.New("Windows chưa cho chụp màn hình (máy tính đang ở màn hình khoá hoặc hộp thoại xin quyền). Hãy thử kết nối lại sau")
				}
				time.Sleep(750 * time.Millisecond)
				err = s.vpipe.Start(args, nil, 6*time.Second)
			}
			if err != nil {
				if s.ctx.Err() != nil {
					return s.ctx.Err()
				}
				s.app.logf("Video %s thất bại: %v", att, err)
				lastErr = err
				failed = append(failed, key(att))
				continue
			}
			s.app.markAttempts(failed, key(att))
			s.crd.Store(crdStyle(att.Enc))
			s.mu.Lock()
			s.encoder = att.String()
			s.lastIDR = time.Now()
			s.mu.Unlock()
			s.videoUp.Store(true)
			tw, th, _ := targetSize(mon, set)
			s.app.logf("Video: %s, %s %d×%d %dfps %dkbps, %s", att, strings.ToUpper(set.Codec), tw, th, set.FPS, set.Kbps, mon.Name)
			return nil
		}
	}
	if lastErr == nil {
		return errors.New("không có bộ mã hoá video phù hợp cho màn hình này")
	}
	// Chi tiết lỗi đã ghi vào nhật ký; client chỉ nhận thông báo ngắn gọn.
	return fmt.Errorf("không khởi động được bộ mã hoá video %s. Mở TailDesk trên máy tính, xem mục Nhật ký hoạt động để biết chi tiết", strings.ToUpper(set.Codec))
}

// focusLoop hỏi Windows ô đang nhận bàn phím khoảng 4 lần/giây, chỉ khi thiết bị cần (bàn phím ảo tự hiện).
func (s *Session) focusLoop() {
	t := time.NewTicker(250 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
		}
		if s.focusWatch.Load() && platform.FocusSupported() {
			s.focus.Store(platform.FocusedField())
		}
	}
}

// captureBlocked: FFmpeg dừng vì Windows từ chối cho chụp màn hình vào lúc này (DXGI_ERROR_ACCESS_DENIED).
func captureBlocked(err error) bool {
	m := strings.ToLower(err.Error())
	return strings.Contains(m, "desktop duplication access denied") || strings.Contains(m, "access lost")
}

// readRTCP đọc phản hồi từ trình duyệt. Khi trình duyệt xin khung hình chính (PLI/FIR) do mất gói
// không phục hồi được, khởi động lại encoder (giới hạn 1 lần/4 giây) để có khung I mới.
func (s *Session) readRTCP(sender *webrtc.RTPSender) {
	for {
		pkts, _, err := sender.ReadRTCP()
		if err != nil {
			return
		}
		for _, p := range pkts {
			switch p.(type) {
			case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
				// Encoder tự phát khung hình chính mỗi 4 giây. Khởi động lại mất khoảng 0,5–1 giây,
				// nên chỉ làm khi khung hình chính kế tiếp còn xa hơn 1,2 giây.
				// Kiểu Chrome Remote Desktop (VP8/VP9) không phát khung chính định kỳ: luôn đáp ứng yêu cầu (tối đa 1 lần/1,5 giây).
				gop := 4 * time.Second
				if s.crd.Load() {
					gop = 1000 * time.Hour
				}
				s.mu.Lock()
				since := time.Since(s.lastIDR)
				due := s.videoUp.Load() && since > 1500*time.Millisecond && gop-since%gop > 1200*time.Millisecond
				if due {
					s.lastIDR = time.Now()
				}
				s.mu.Unlock()
				if due {
					go s.startVideo()
				}
			}
		}
	}
}

// watchdog tự khởi động lại encoder khi FFmpeg dừng (ví dụ đổi độ phân giải, màn hình UAC).
func (s *Session) watchdog() {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
			if !s.videoUp.Load() {
				continue
			}
			changed := s.syncMonitors()
			if changed || !s.vpipe.Healthy(4*time.Second) {
				if !changed {
					s.app.logf("Video bị gián đoạn – khởi động lại")
				}
				s.startVideo()
				s.sendMonitors()
			}
		}
	}
}

func (s *Session) statsLoop() {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	last := time.Now()
	for {
		select {
		case <-s.ctx.Done():
			return
		case now := <-t.C:
			dt := now.Sub(last).Seconds()
			last = now
			f := float64(s.frames.Swap(0)) / dt
			kb := float64(s.bytes.Swap(0)) * 8 / 1000 / dt
			s.mu.Lock()
			w, h, _ := targetSize(s.mon, s.effective())
			s.stats = SessionStats{FPS: math.Round(f), Kbps: math.Round(kb), Encoder: s.encoder, Codec: s.settings.Codec, Width: w, Height: h, Monitor: s.settings.Monitor, Inputs: s.inputs.Load()}
			st := s.stats
			s.mu.Unlock()
			s.send("stats", st)
		}
	}
}

func (s *Session) Stats() SessionStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats
}

func (s *Session) send(kind string, v any) {
	s.mu.Lock()
	dc := s.dc
	s.mu.Unlock()
	if dc == nil || dc.ReadyState() != webrtc.DataChannelStateOpen {
		return
	}
	b, err := json.Marshal([]any{kind, v})
	if err != nil {
		return
	}
	// Gửi dạng VĂN BẢN. Trước bản 1.2.5 gửi dạng nhị phân nên trình duyệt không đọc được: thiết bị không
	// nhận được danh sách màn hình, vị trí con trỏ, trạng thái… từ máy tính.
	dc.SendText(string(b))
}

func (s *Session) sendMonitors() {
	vdMax, _ := s.app.vdMax()
	vdCount := s.app.vdCount()
	s.mu.Lock()
	eff := s.effective()
	w, h, _ := targetSize(s.mon, eff)
	info := map[string]any{
		"monitors": s.monitors, "current": s.settings.Monitor, "codec": s.settings.Codec,
		"encoder": s.encoder, "width": w, "height": h, "fps": s.settings.FPS, "kbps": s.settings.Kbps,
		"nowKbps": eff.Kbps, "nowFps": eff.FPS, "abr": s.abr.on, "path": s.path, "relay": s.relay,
		"mode": s.settings.Mode, "pen": platform.PenSupported(), "touch": platform.PenSupported(), "host": s.app.cfg.Get().Name,
		"caps": mediaCaps(), "audioOut": s.settings.AudioOut, "priv": platform.IntegrityNote(),
		"vdMax": vdMax, "vdCount": vdCount, "virtual": s.vdisplay != nil, "files": 1, "clipImg": 1,
		"crd": s.crd.Load(), "c444": s.settings.c444,
	}
	s.mu.Unlock()
	s.send("hello", info)
}

func (s *Session) onOpen() {
	first := false
	s.openOnce.Do(func() { first = true })
	if !first {
		return
	}
	close(s.opened)
	s.updatePlayoutID()
	s.sendMonitors()
	if s.displayMsg != "" {
		s.send("mediainfo", map[string]string{"display": s.displayMsg})
	}
	s.app.notify("TailDesk", s.Caller.Name+" đã kết nối")
	go s.cursorLoop()
}

// cursorLoop gửi vị trí và hình dạng con trỏ của host cho client (~120 lần/giây khi có thay đổi).
func (s *Session) cursorLoop() {
	t := time.NewTicker(8 * time.Millisecond)
	defer t.Stop()
	var desk platform.DeskFollower
	if platform.DesktopFollowing() { // chế độ dịch vụ: đọc con trỏ của desktop đang hiển thị (kể cả màn hình khoá)
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
	}
	var last platform.CursorState
	var lastCaret platform.Caret
	lastNoPos := false
	lastSent := time.Time{}
	tick := 0
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
		}
		tick++
		// Khoảng 100 ms một lần: báo client khi người dùng đang ở ô nhập chữ (để tự hiện bàn phím).
		if tick%12 == 0 {
			s.mu.Lock()
			curMon := s.mon
			s.mu.Unlock()
			f, _ := s.focus.Load().(platform.FocusField)
			cr, noPos := pickCaret(platform.GetCaret(), f, s.focusWatch.Load(), curMon)
			if cr.Active != lastCaret.Active || noPos != lastNoPos || (cr.Active && (abs(cr.X-lastCaret.X) > 4 || abs(cr.Y-lastCaret.Y) > 4)) {
				s.mu.Lock()
				mon := s.mon
				s.mu.Unlock()
				s.send("caret", []any{cr.Active, cr.X - mon.X, cr.Y - mon.Y, cr.H, noPos})
				lastCaret, lastNoPos = cr, noPos
			}
		}
		desk.Follow()
		c := platform.GetCursor()
		s.curHidden.Store(!c.Visible)
		if c == last && time.Since(lastSent) < time.Second {
			continue
		}
		if c.Visible && c.Handle != 0 {
			s.mu.Lock()
			sent := s.sentShapes[c.Handle]
			s.sentShapes[c.Handle] = true
			s.mu.Unlock()
			if !sent {
				s.send("shape", map[string]any{"id": fmt.Sprint(c.Handle), "shape": platform.GetCursorShape(c.Handle)})
			}
		}
		s.mu.Lock()
		mon := s.mon
		s.mu.Unlock()
		s.send("cur", []any{c.X - mon.X, c.Y - mon.Y, c.Visible, fmt.Sprint(c.Handle)})
		last, lastSent = c, time.Now()
	}
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func num(v any) float64 {
	f, _ := v.(float64)
	return f
}

func boolv(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x != 0
	}
	return false
}

// toScreen đổi toạ độ chuẩn hoá (0..1) trên màn hình đang xem sang pixel thật của Windows.
func (s *Session) toScreen(nx, ny float64) (int, int) {
	s.mu.Lock()
	m := s.mon
	s.mu.Unlock()
	if nx < 0 || nx > 1 || ny < 0 || ny > 1 {
		// Đang kéo thả và con trỏ đã ra ngoài khung của cửa sổ này: cho đi tiếp sang màn hình bên cạnh trên máy host,
		// chỉ giới hạn trong toàn bộ vùng desktop.
		vx, vy, vw, vh := platform.VirtualScreen()
		x := m.X + int(math.Round(nx*float64(m.W-1)))
		y := m.Y + int(math.Round(ny*float64(m.H-1)))
		return max(vx, min(vx+vw-1, x)), max(vy, min(vy+vh-1, y))
	}
	return m.X + int(math.Round(nx*float64(m.W-1))), m.Y + int(math.Round(ny*float64(m.H-1)))
}

// moveRel: chuột bị khoá ở thiết bị gửi độ dời. Khi con trỏ Windows đang HIỆN (màn hình làm việc, menu của game), con trỏ
// được đặt thẳng tới vị trí mới theo tỉ lệ 1:1 – không qua bộ tăng tốc chuột của Windows – nên thiết bị vẽ trước được
// đúng vị trí con trỏ mà không phải chờ hình về. Khi con trỏ đang ẨN (game đang điều khiển góc nhìn), gửi độ dời thô
// đúng như game cần.
func (s *Session) moveRel(dx, dy int) {
	if dx == 0 && dy == 0 {
		return
	}
	now := time.Now()
	s.relMu.Lock()
	defer s.relMu.Unlock()
	vis := !s.curHidden.Load()
	if now.Sub(s.relAt) > 120*time.Millisecond || vis != s.relVisible { // lâu chưa di chuyển, hoặc con trỏ vừa hiện/ẩn → lấy lại vị trí thật
		c := platform.GetCursor()
		s.relX, s.relY, s.relVisible = c.X, c.Y, vis
	}
	s.relAt = now
	if !s.relVisible {
		s.inj.MoveRel(dx, dy)
		return
	}
	vx, vy, vw, vh := platform.VirtualScreen()
	s.relX = max(vx, min(vx+vw-1, s.relX+dx))
	s.relY = max(vy, min(vy+vh-1, s.relY+dy))
	s.inj.MoveAbs(s.relX, s.relY)
}

// handle xử lý thông điệp điều khiển từ client: ["loại", tham số...]
func (s *Session) handle(data []byte) {
	var a []any
	if json.Unmarshal(data, &a) != nil || len(a) == 0 {
		return
	}
	kind, _ := a[0].(string)
	s.inputs.Add(1)
	arg := func(i int) any {
		if i < len(a) {
			return a[i]
		}
		return nil
	}
	switch kind {
	case "m": // di chuyển tuyệt đối: ["m", x, y, số thứ tự]
		if q := num(arg(3)); q > 0 { // lệnh đến trễ hơn một lệnh mới hơn (kênh nhanh không giữ thứ tự) → bỏ
			s.relMu.Lock()
			stale := q < s.fastSeq
			if !stale {
				s.fastSeq = q
			}
			s.relMu.Unlock()
			if stale {
				return
			}
		}
		x, y := s.toScreen(num(arg(1)), num(arg(2)))
		s.inj.MoveAbs(x, y)
	case "r": // di chuyển tương đối (chế độ game/khoá chuột)
		s.moveRel(int(num(arg(1))), int(num(arg(2))))
	case "b": // nút chuột
		s.inj.Button(int(num(arg(1))), boolv(arg(2)))
	case "w": // cuộn
		s.inj.Wheel(int(num(arg(1))), int(num(arg(2))))
	case "k": // phím
		code, _ := arg(1).(string)
		s.inj.KeyCode(code, boolv(arg(2)))
	case "t": // gõ chữ Unicode
		txt, _ := arg(1).(string)
		s.inj.Text(txt)
	case "tc": // chạm trực tiếp: ["tc", pha, mã ngón, x, y, lực, rộng, cao] – Windows nhận như màn hình cảm ứng thật
		phase, _ := arg(1).(string)
		x, y := s.toScreen(num(arg(3)), num(arg(4)))
		s.mu.Lock()
		mw, mh := s.mon.W, s.mon.H
		s.mu.Unlock()
		ok := s.inj.Touch(platform.TouchEvent{Phase: phase, ID: int(num(arg(2))), X: x, Y: y, Pressure: num(arg(5)),
			RX: int(num(arg(6)) * float64(mw) / 2), RY: int(num(arg(7)) * float64(mh) / 2)})
		if !ok && s.touchWarned.CompareAndSwap(false, true) {
			s.mediaInfo("touch", "Windows không nhận thao tác chạm ảo ("+s.inj.TouchError()+")")
		}
	case "p": // bút cảm ứng
		phase, _ := arg(1).(string)
		x, y := s.toScreen(num(arg(2)), num(arg(3)))
		e := platform.PenEvent{Phase: phase, X: x, Y: y, Pressure: num(arg(4)), TiltX: int(num(arg(5))), TiltY: int(num(arg(6))),
			Eraser: boolv(arg(7)), Barrel: boolv(arg(8)), Twist: int(num(arg(9)))}
		if !s.inj.Pen(e) { // Windows quá cũ: giả lập bằng chuột
			s.inj.MoveAbs(x, y)
			switch phase {
			case "down":
				s.inj.Button(0, true)
			case "up", "leave":
				s.inj.Button(0, false)
			}
		}
	case "release":
		s.inj.ReleaseAll()
	case "mon": // đổi màn hình
		go s.switchMonitor(int(num(arg(1))))
	case "q": // đổi chất lượng
		b, _ := json.Marshal(arg(1))
		var q StreamSettings
		json.Unmarshal(b, &q)
		s.mu.Lock()
		if q.FPS > 0 {
			s.settings.FPS = q.FPS
		}
		if q.Kbps > 0 {
			s.settings.Kbps = q.Kbps
		}
		if q.Mode != "" {
			s.settings.Mode = q.Mode
		}
		s.settings.ColorAccurate = q.ColorAccurate
		s.settings.DrawCursor = q.DrawCursor
		s.settings.Smooth = q.Smooth
		s.settings.ZeroDelay = q.ZeroDelay
		if q.AudioOut != "" {
			s.settings.AudioOut = q.AudioOut
		}
		s.settings.MaxW, s.settings.MaxH = q.MaxW, q.MaxH
		s.settings.normalize(s.app.cfg.Get())
		if s.abr.on { // người dùng đổi mức tối đa: giữ mức đang dùng nếu vẫn nằm trong giới hạn mới
			s.abr.ceil = s.settings.Kbps
			s.abr.floor = min(s.abr.floor, s.abr.ceil)
			s.abr.target = max(s.abr.floor, min(s.abr.target, s.abr.ceil))
		}
		s.mu.Unlock()
		go func() {
			s.applyAudioOut()
			s.updatePlayoutID()
			if err := s.startVideo(); err == nil {
				s.sendMonitors()
			}
		}()
	case "clip": // client gửi clipboard sang host
		txt, _ := arg(1).(string)
		s.lastClip.Store(txt)
		// Máy tính đang giữ đúng đoạn chữ này rồi (vd vừa chép ở chính máy tính, kèm định dạng) → không ghi đè, kẻo mất
		// định dạng, công thức… chỉ còn chữ trơn.
		if txt != "" && platform.GetClipboard() == txt {
			break
		}
		platform.SetClipboard(txt)
		s.mu.Lock()
		x := s.files
		s.mu.Unlock()
		if x != nil {
			x.markOwn()
		}
	case "clipget": // client lấy clipboard của host
		s.send("clip", platform.GetClipboard())
	case "offer": // client bật camera/micro → thương lượng lại
		sdp, _ := arg(1).(string)
		go s.renegotiate(sdp)
	case "gp": // tay cầm: ["gp", số, nút, LT, RT, LX, LY, RX, RY]
		s.gamepad(int(num(arg(1))), platform.XUSBReport{
			Buttons: uint16(num(arg(2))), LeftTrigger: uint8(num(arg(3))), RightTrigger: uint8(num(arg(4))),
			LX: int16(num(arg(5))), LY: int16(num(arg(6))), RX: int16(num(arg(7))), RY: int16(num(arg(8))),
		})
	case "gpc": // tay cầm rút ra
		if !boolv(arg(2)) {
			s.mu.Lock()
			pads := s.pads
			s.mu.Unlock()
			if pads != nil {
				pads.Remove(int(num(arg(1))))
			}
		}
	case "kbd": // ["kbd", {watch}] – thiết bị cần biết khi nào con trỏ đang ở ô nhập chữ
		if m, ok := arg(1).(map[string]any); ok {
			w, _ := m["watch"].(bool)
			s.focusWatch.Store(w)
		}
	case "aout": // ["aout", "client"|"host"|"both"] – đổi nơi phát tiếng, không đụng tới hình
		if v, _ := arg(1).(string); v == "client" || v == "host" || v == "both" {
			s.mu.Lock()
			s.settings.AudioOut = v
			s.mu.Unlock()
			go s.applyAudioOut()
		}
	case "media": // ["media", {cam, mic, micDefault}] – thiết bị bật/tắt camera, micro của nó
		if m, ok := arg(1).(map[string]any); ok {
			b := func(k string) bool { v, _ := m[k].(bool); return v }
			go s.setMedia(b("cam"), b("mic"), b("micDefault"))
		}
	case "net": // ["net", {loss, rtt, kbps, fps}] – thiết bị báo chất lượng đường truyền mỗi giây
		b, _ := json.Marshal(arg(1))
		var sm abrSample
		if json.Unmarshal(b, &sm) != nil {
			return
		}
		s.mu.Lock()
		sent := s.stats.Kbps
		n, why := s.abr.observe(time.Now(), sm, sent)
		ceil := s.abr.ceil
		s.mu.Unlock()
		if n > 0 && s.videoUp.Load() {
			s.app.logf("Phiên %s: %s → bitrate %.1f Mbps (tối đa %.1f)", s.ID, why, float64(n)/1000, float64(ceil)/1000)
			go func() {
				if s.startVideo() == nil {
					s.sendMonitors()
				}
			}()
		}
	case "bye": // thiết bị chủ động ngắt → dọn dẹp ngay, không chờ hết thời gian chờ mạng
		go s.Close("Thiết bị đã ngắt kết nối")
	case "hi": // client hỏi lại thông tin phiên (màn hình, codec, encoder)
		s.sendMonitors()
	case "ping":
		s.send("pong", arg(1))
	}
}

func (s *Session) switchMonitor(i int) {
	ms, err := platform.ListMonitors()
	if err != nil || i < 0 || i >= len(ms) {
		return
	}
	s.mu.Lock()
	s.monitors = ms
	s.settings.Monitor = i
	s.mon = ms[i]
	m := s.mon
	s.mu.Unlock()
	// Không tự di chuột của máy host: chỉ di khi thiết bị điều khiển gửi thao tác chuột.
	if err := s.startVideo(); err != nil {
		s.app.logf("Không chuyển được sang %s: %v", m.Name, err)
	}
	s.sendMonitors()
}

// Close kết thúc phiên và giải phóng tài nguyên.
func (s *Session) Close(reason string) {
	s.closeOnce.Do(func() { s.close(reason) })
}

func (s *Session) close(reason string) {
	s.app.logf("Phiên %s kết thúc (%s): đã nhận %d lệnh điều khiển", s.ID, reason, s.inputs.Load())
	s.send("bye", reason)
	s.cancel()
	s.inj.Close()
	s.vdisplay.Remove()
	s.app.releaseOnly(s, false) // phiên cuối dùng "chỉ màn hình ảo" rời đi → bật lại màn hình thật
	s.mu.Lock()
	pads, cam := s.pads, s.cam
	s.pads, s.cam = nil, nil
	s.mu.Unlock()
	if pads != nil {
		pads.Close()
	}
	if cam != nil {
		cam.Close()
	}
	s.app.mu.Lock()
	if s.app.camOwner == s {
		s.app.camOwner = nil
	}
	s.app.mu.Unlock()
	s.app.restoreMic(s)      // trả lại micro mặc định nếu phiên này đang mượn
	s.app.hostMute(s, false) // trả lại trạng thái loa như trước khi kết nối (nếu không còn phiên nào cần tắt)
	if s.vpipe != nil {
		s.vpipe.Close()
	}
	if s.apipe != nil {
		s.apipe.Close()
	}
	go func() {
		time.Sleep(200 * time.Millisecond)
		s.pc.Close()
	}()
	s.app.removeSession(s, reason)
}

// applyAudioOut: "client" = chỉ phát trên thiết bị → tắt tiếng loa máy host trong lúc điều khiển.
func (s *Session) applyAudioOut() {
	s.mu.Lock()
	want := s.settings.Audio && s.settings.AudioOut == "client"
	s.mu.Unlock()
	s.app.hostMute(s, want)
}

// hostMute: phiên s muốn (want) hoặc không muốn loa máy host bị tắt tiếng. Nhiều phiên dùng chung một trạng thái:
// loa chỉ được bật lại (đúng như trước khi kết nối) khi không còn phiên nào cần tắt.
func (a *App) hostMute(s *Session, want bool) {
	a.muteMu.Lock()
	defer a.muteMu.Unlock()
	if want == a.muteUsers[s] {
		return
	}
	if want {
		if len(a.muteUsers) == 0 {
			prev, err := platform.SetSpeakerMute(true)
			if err != nil {
				a.logf("Không tắt được tiếng loa máy host: %v", err)
				return
			}
			a.mutePrev = prev
		}
		if a.muteUsers == nil {
			a.muteUsers = map[*Session]bool{}
		}
		a.muteUsers[s] = true
		return
	}
	delete(a.muteUsers, s)
	if len(a.muteUsers) == 0 {
		platform.SetSpeakerMute(a.mutePrev)
	}
}

// gamepad cập nhật tay cầm ảo; tự kết nối driver ở lần dùng đầu.
func (s *Session) gamepad(idx int, r platform.XUSBReport) {
	s.mu.Lock()
	if s.pads == nil {
		if s.padErr {
			s.mu.Unlock()
			return
		}
		p, err := platform.NewGamepads()
		if err != nil {
			s.padErr = true
			s.mu.Unlock()
			s.mediaInfo("gamepad", err.Error())
			return
		}
		s.pads = p
		s.mu.Unlock()
		s.mediaInfo("gamepad", "ok")
		s.mu.Lock()
	}
	pads := s.pads
	s.mu.Unlock()
	if err := pads.Update(idx, r, func(large, small uint8) { s.send("rumble", []int{idx, int(large), int(small)}) }); err != nil {
		s.app.logf("Tay cầm %d: %v", idx+1, err)
	}
}

const playoutDelayURI = "http://www.webrtc.org/experiments/rtp-hdrext/playout-delay"

// updatePlayoutID tìm ID của phần mở rộng playout-delay đã thoả thuận với trình duyệt.
// Khi client bật "Chống xé hình: Bật" thì không gửi, để trình duyệt tự giữ bộ đệm cho mượt.
func (s *Session) updatePlayoutID() {
	s.mu.Lock()
	zero := s.settings.ZeroDelay
	snd := s.vsender
	s.mu.Unlock()
	if snd == nil {
		return
	}
	var id int32
	if zero {
		for _, e := range snd.GetParameters().HeaderExtensions {
			if e.URI == playoutDelayURI {
				id = int32(e.ID)
			}
		}
	}
	if s.playoutID.Swap(id) != id {
		s.app.logf("Hiển thị tức thì (playout-delay=0): %v", id > 0)
	}
}

// firstStart bật encoder ngay khi kết nối thông. Nếu không bật được, báo lý do cho thiết bị rồi đóng phiên.
func (s *Session) firstStart() {
	go s.watchPath()
	err := s.startVideo()
	if err == nil || s.ctx.Err() != nil {
		s.sendMonitors() // cập nhật tên encoder cho thiết bị
		return
	}
	s.app.logf("Không tạo được hình cho %s: %v", s.Caller.Name, err)
	select { // chờ kênh điều khiển mở để gửi được lý do
	case <-s.opened:
	case <-time.After(3 * time.Second):
	}
	s.Close(err.Error())
}

// watchPath theo dõi đường Tailscale tới thiết bị trong suốt phiên.
//   - Lúc đầu Tailscale hay đi vòng qua máy chủ trung chuyển rồi mới nối thẳng sau vài giây: "tailscale ping" thúc nó thử nối
//     thẳng ngay. Khi Tailscale chuyển sang nối thẳng, hình/tiếng tự đi đường mới (không cần kết nối lại) – ở đây chỉ cập nhật
//     thông số và cho bộ tự chỉnh bitrate tăng nhanh lại.
//   - Vẫn đi vòng thì chạy chẩn đoán mạng và báo cho thiết bị biết nguyên nhân, cách sửa.
func (s *Session) watchPath() {
	ip := net.ParseIP(s.Caller.IP)
	if ip == nil || (!isTailscaleIP(ip) && !testMode) || s.path == "direct" {
		return
	}
	s.app.logf("Phiên %s: đường Tailscale tới thiết bị lúc bắt đầu: %s %s", s.ID, s.path, s.relay)
	if strings.HasPrefix(s.path, "ts") && s.path != "ts-direct" {
		go func() {
			out, _ := runTSAll(30*time.Second, "ping", "--c=20", "--timeout=2s", "--until-direct=true", ip.String())
			last := strings.TrimSpace(string(out))
			if i := strings.LastIndex(last, "\n"); i >= 0 {
				last = last[i+1:]
			}
			s.app.logf("Phiên %s: tailscale ping %s → %s", s.ID, ip, last)
		}()
	}
	diagSent := false
	tick := time.NewTicker(4 * time.Second)
	defer tick.Stop()
	for n := 0; ; n++ {
		select {
		case <-s.ctx.Done():
			return
		case <-tick.C:
		}
		path, relay := netPath(ip)
		s.mu.Lock()
		old := s.path
		if path != old && path != "ts" {
			s.path, s.relay = path, relay
			if path == "ts-direct" || path == "ts-peer" {
				s.abr.pathImproved()
			}
		}
		s.mu.Unlock()
		if path != old && path != "ts" {
			switch path {
			case "ts-direct":
				s.app.logf("Phiên %s: Tailscale đã nối thẳng tới thiết bị (trước đó %s)", s.ID, old)
			case "ts-peer":
				s.app.logf("Phiên %s: Tailscale chuyển sang đi qua trạm trung chuyển riêng (peer relay) %s (trước đó %s)", s.ID, relay, old)
			default:
				s.app.logf("Phiên %s: đường Tailscale tới thiết bị đổi: %s → %s %s", s.ID, old, path, relay)
			}
			s.sendMonitors()
		}
		// Đi vòng quá 15 giây: chẩn đoán phía máy tính và gửi kết luận cho thiết bị (một lần mỗi phiên).
		if path == "ts-relay" && !diagSent && n >= 3 {
			diagSent = true
			go func() {
				if d := s.app.runNetDiag(false); d != nil {
					s.send("netdiag", map[string]any{"verdict": d.Verdict, "advice": d.Advice, "relay": relay})
				}
			}()
		}
	}
}

// addVirtualDisplay cắm một màn hình ảo đúng độ phân giải của thiết bị và chuyển phiên sang màn hình đó.
// only = tắt thêm các màn hình thật. Nếu có bước nào không thành, phiên tiếp tục ở chế độ xem màn hình
// có sẵn và thiết bị được báo rõ lý do.
func (s *Session) addVirtualDisplay(only bool) {
	s.app.vdMu.Lock() // hai cửa sổ cùng xin màn hình ảo: xong phiên này mới tới phiên kia (kẻo tắt nhầm màn hình ảo của nhau)
	defer s.app.vdMu.Unlock()
	w, h := s.settings.ClientW&^1, s.settings.ClientH&^1
	if w < 640 || h < 480 || w > 3840 || h > 2160 {
		w, h = 1920, 1080
	}
	hz := 60
	if s.settings.FPS > 60 {
		hz = s.settings.FPS
	}
	vd, err := platform.AddVirtualDisplay(w, h, hz, s.app.logf)
	if err != nil {
		s.app.logf("Màn hình ảo: KHÔNG tạo được – %v", err)
		s.displayMsg = err.Error()
		return
	}
	if only {
		if !s.app.disableOtherDisplays(s, vd.Device) {
			s.app.logf("Màn hình ảo: không tắt được màn hình thật, chuyển sang chế độ màn hình phụ")
			only = false
		} else {
			s.onlyMode = true
			time.Sleep(1500 * time.Millisecond)
			if !vd.Alive() { // màn hình ảo biến mất sau khi tắt màn hình thật → bật lại ngay
				s.app.logf("Màn hình ảo: biến mất sau khi tắt màn hình thật – bật lại màn hình thật")
				vd.Remove()
				s.app.releaseOnly(s, true)
				s.onlyMode = false
				s.displayMsg = "Màn hình ảo biến mất khi tắt màn hình thật; đã bật lại màn hình thật"
				return
			}
		}
	}
	ms, err := platform.ListMonitors()
	idx := -1
	for i := range ms {
		if ms[i].Device == vd.Device {
			ms[i].Name = "Màn hình ảo"
			idx = i
		}
	}
	if err != nil || idx < 0 {
		s.app.logf("Màn hình ảo: không còn thấy %s trong danh sách màn hình", vd.Device)
		vd.Remove()
		if s.onlyMode {
			s.app.releaseOnly(s, true)
			s.onlyMode = false
		}
		s.displayMsg = "Màn hình ảo vừa tạo đã biến mất"
		return
	}
	s.vdisplay = vd
	m := ms[idx]
	s.monitors, s.mon, s.settings.Monitor = ms, m, idx
	s.settings.MaxW, s.settings.MaxH = 0, 0 // truyền đúng độ phân giải của màn hình ảo
	s.displayMsg = fmt.Sprintf("ok:%d×%d", m.W, m.H)
	if only {
		s.displayMsg = fmt.Sprintf("only:%d×%d", m.W, m.H)
	}
	s.app.logf("Màn hình ảo %d×%d sẵn sàng cho %s (chỉ dùng màn hình ảo: %v)", m.W, m.H, s.Caller.Name, only)
}

// syncMonitors đối chiếu màn hình phiên đang xem với danh sách màn hình thật của Windows (màn hình có thể
// bị rút, đổi vị trí, đổi độ phân giải). Trả về true nếu cần khởi động lại bộ mã hoá.
func (s *Session) syncMonitors() bool {
	ms, err := platform.ListMonitors()
	if err != nil || len(ms) == 0 {
		return false
	}
	s.mu.Lock()
	cur, vd := s.mon, s.vdisplay
	idx := -1
	for i := range ms {
		if vd != nil && ms[i].Device == vd.Device {
			ms[i].Name = "Màn hình ảo"
		}
		if ms[i].Device == cur.Device {
			idx = i
		}
	}
	lost := idx < 0
	if lost { // màn hình đang xem không còn → về màn hình chính
		idx = 0
		for i := range ms {
			if ms[i].Primary {
				idx = i
			}
		}
	}
	nm := ms[idx]
	restart := lost || nm.Adapter != cur.Adapter || nm.Output != cur.Output || nm.W != cur.W || nm.H != cur.H
	notify := restart || nm.X != cur.X || nm.Y != cur.Y || len(ms) != len(s.monitors)
	s.monitors, s.mon, s.settings.Monitor = ms, nm, idx
	s.mu.Unlock()
	if lost {
		s.app.logf("Màn hình đang xem (%s) không còn – chuyển sang %s", cur.Device, nm.Name)
		if vd != nil && cur.Device == vd.Device {
			s.send("mediainfo", map[string]string{"display": "Màn hình ảo đã bị rút khỏi máy tính, đang xem màn hình có sẵn"})
		}
	}
	if notify && !restart {
		s.sendMonitors()
	}
	return restart
}

// iceSummary tóm tắt các địa chỉ mạng hai bên đưa ra (để tìm nguyên nhân khi không kết nối được).
// Địa chỉ ".local" là địa chỉ trình duyệt đã ẩn: máy host không đọc được, nhưng vẫn kết nối được khi
// địa chỉ của máy host liên lạc được từ thiết bị.
func iceSummary(offerSDP, answerSDP string) string {
	list := func(sdp string) (ips []string, hidden int) {
		for _, ln := range strings.Split(sdp, "\n") {
			ln = strings.TrimSpace(ln)
			if !strings.HasPrefix(ln, "a=candidate:") {
				continue
			}
			f := strings.Fields(ln)
			if len(f) < 8 || strings.ToLower(f[2]) != "udp" {
				continue
			}
			if strings.HasSuffix(f[4], ".local") {
				hidden++
			} else {
				ips = append(ips, f[4]+":"+f[5])
			}
		}
		return
	}
	remote, hidden := list(offerSDP)
	local, _ := list(answerSDP)
	return fmt.Sprintf("thiết bị đưa ra %d địa chỉ (%d bị ẩn .local) %v; máy host đưa ra %v", len(remote)+hidden, hidden, remote, local)
}

func slicesContains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
