package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/rtp"

	"taildesk/host/internal/platform"
)

// StreamSettings là các lựa chọn chất lượng client gửi lên.
type StreamSettings struct {
	Codecs        []string `json:"codecs"` // thứ tự codec client muốn (đã lọc theo khả năng giải mã)
	Codec         string   `json:"codec"`  // codec được chọn cuối cùng
	FPS           int      `json:"fps"`
	Kbps          int      `json:"kbps"`
	Monitor       int      `json:"monitor"`
	Mode          string   `json:"mode"` // gaming | balanced | graphics
	MaxW          int      `json:"maxW"` // 0 = độ phân giải gốc
	MaxH          int      `json:"maxH"`
	Audio         bool     `json:"audio"`
	ColorAccurate bool     `json:"colorAccurate"` // chuyển màu BT.709 bằng CPU, chính xác nhất cho đồ hoạ
	DrawCursor    bool     `json:"drawCursor"`    // vẽ con trỏ chuột thẳng vào hình (thay cho con trỏ do client vẽ)
	Smooth        bool     `json:"smooth"`        // chống vỡ hình khi bitrate thấp: bộ đệm mã hoá lớn hơn một chút
	Display       string   `json:"display"`       // clone = xem màn hình có sẵn, extend = thêm màn hình phụ ảo
	ClientW       int      `json:"clientW"`       // độ phân giải màn hình của thiết bị (dùng cho màn hình phụ)
	ClientH       int      `json:"clientH"`
	ZeroDelay     bool     `json:"zeroDelay"` // yêu cầu trình duyệt hiển thị ngay (playout-delay = 0)
	AudioOut      string   `json:"audioOut"`  // client | host | both: âm thanh phát ở đâu
	Direct        bool     `json:"direct"`    // thử truyền hình/tiếng thẳng qua Internet (ngoài Tailscale) – dùng khi Tailscale phải đi vòng
	ABR           bool     `json:"abr"`       // thiết bị có báo chất lượng mạng → máy host tự chỉnh bitrate (bitrate đã chọn là mức tối đa)
	Soft          bool     `json:"soft"`      // mã hoá bằng CPU kiểu Chrome Remote Desktop dù máy có encoder phần cứng cho codec này
	Chroma444     []string `json:"c444"`      // các codec mà thiết bị nhận được ở dạng 4:4:4 (AV1/VP9 profile 1)
	Tab           string   `json:"tab"`
	c444          bool     // phiên này gửi hình 4:4:4 (quyết định lúc bắt tay, không đổi giữa phiên vì phải khớp SDP)
	exact         bool     // bitrate là giới hạn đúng của đường truyền (tự chỉnh theo mạng) → không cộng thêm cho H.264       // mã của tab/cửa sổ client: kết nối lại từ đúng tab đó thì thay phiên cũ, tab khác thì chạy song song
}

func (s *StreamSettings) normalize(cfg Config) {
	if s.FPS <= 0 {
		s.FPS = cfg.DefaultFPS
	}
	if s.FPS > 240 {
		s.FPS = 240
	}
	if s.Kbps <= 0 {
		s.Kbps = cfg.DefaultKbps
	}
	if s.Kbps < 1000 {
		s.Kbps = 1000
	}
	if s.Kbps > 300000 {
		s.Kbps = 300000
	}
	switch s.AudioOut {
	case "client", "host", "both":
	default:
		s.AudioOut = "both"
	}
	switch s.Mode {
	case "gaming", "balanced", "graphics":
	default:
		s.Mode = cfg.DefaultMode
	}
}

// targetSize tính kích thước khung hình gửi đi (giữ tỉ lệ, số chẵn).
func targetSize(mon platform.Monitor, s StreamSettings) (int, int, bool) {
	w, h := mon.W, mon.H
	if s.MaxW > 0 && s.MaxH > 0 && (w > s.MaxW || h > s.MaxH) {
		r := minf(float64(s.MaxW)/float64(w), float64(s.MaxH)/float64(h))
		w, h = int(float64(w)*r)&^1, int(float64(h)*r)&^1
		return w, h, true
	}
	return w &^ 1, h &^ 1, w%2 != 0 || h%2 != 0
}

func minf(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

type videoAttempt struct {
	Enc      Encoder
	ZeroCopy bool // khung hình ở lại trên GPU từ lúc chụp đến lúc mã hoá
	Safe     bool // chỉ dùng tham số tối thiểu (phòng khi bản FFmpeg không nhận tham số tinh chỉnh)
	Direct   bool // qua RAM nhưng đưa thẳng ảnh BGRA cho encoder (GPU đổi màu), bỏ bước đổi màu bằng CPU
}

func (a videoAttempt) String() string {
	s := a.Enc.Name + " (qua RAM)"
	if a.ZeroCopy {
		s = a.Enc.Name + " (GPU trực tiếp)"
	} else if a.Direct {
		s = a.Enc.Name + " (qua RAM, GPU đổi màu)"
	}
	if a.Safe {
		s += " [cơ bản]"
	}
	return s
}

func videoPlan(encs []Encoder, s StreamSettings, mon platform.Monitor) []videoAttempt {
	var plan []videoAttempt
	_, _, scaled := targetSize(mon, s)
	for _, e := range encoderPlan(encs, s.Codec, mon, s.Soft) {
		zc := e.Vendor == mon.Vendor && e.Vendor != "cpu" && !s.ColorAccurate
		if zc && e.Vendor != "intel" && scaled {
			zc = false // NVENC/AMF không tự thu nhỏ được khung d3d11 → đi qua RAM
		}
		if zc {
			plan = append(plan, videoAttempt{Enc: e, ZeroCopy: true}, videoAttempt{Enc: e, ZeroCopy: true, Safe: true})
		}
		// Chế độ chơi game, không thu nhỏ: NVENC/AMF nhận thẳng ảnh BGRA, đỡ một lần đổi màu bằng CPU mỗi khung hình.
		// Các chế độ khác giữ cách đổi màu BT.709 chính xác bằng CPU.
		if s.Mode == "gaming" && !scaled && !s.ColorAccurate && (e.Vendor == "nvidia" || e.Vendor == "amd") {
			plan = append(plan, videoAttempt{Enc: e, Direct: true})
		}
		plan = append(plan, videoAttempt{Enc: e}, videoAttempt{Enc: e, Safe: true})
	}
	return plan
}

// buildVideoArgs tạo dòng lệnh FFmpeg: chụp màn hình bằng Desktop Duplication (ddagrab),
// mã hoá phần cứng độ trễ thấp và đẩy ra RTP tới cổng nội bộ.
func buildVideoArgs(a videoAttempt, mon platform.Monitor, s StreamSettings, port int) []string {
	w, h, scaled := targetSize(mon, s)
	args := []string{"-hide_banner", "-nostdin", "-loglevel", "warning",
		"-init_hw_device", fmt.Sprintf("d3d11va=d3d:%d", mon.Adapter), "-filter_hw_device", "d3d"}
	draw := 0
	if s.DrawCursor {
		draw = 1
	}
	graph := fmt.Sprintf("ddagrab=output_idx=%d:framerate=%d:draw_mouse=%d:dup_frames=1", mon.Output, s.FPS, draw)

	switch {
	case a.ZeroCopy && a.Enc.Vendor == "intel":
		args = append(args, "-init_hw_device", "qsv=qs@d3d")
		graph += ",hwmap=derive_device=qsv,format=qsv"
		if scaled {
			graph += fmt.Sprintf(",scale_qsv=w=%d:h=%d:format=nv12", w, h)
		} else {
			graph += ",scale_qsv=format=nv12"
		}
	case a.ZeroCopy:
		// NVENC/AMF nhận thẳng khung BGRA trên GPU và tự chuyển màu theo BT.709 (VUI).
	default:
		if a.Enc.Vendor != mon.Vendor && a.Enc.Vendor != "cpu" {
			// Chụp ở GPU này, mã hoá ở GPU khác (vd màn hình nối card NVIDIA, mã hoá bằng AMD/Intel).
			// Thêm một thiết bị d3d11 thứ hai để FFmpeg KHÔNG tự gắn encoder vào GPU chụp hình;
			// encoder sẽ tự chọn đúng GPU của nó (giống lúc dò encoder).
			args = append(args, "-init_hw_device", fmt.Sprintf("d3d11va=d3d_b:%d", mon.Adapter))
		}
		if a.Enc.Vendor == "intel" {
			args = append(args, "-init_hw_device", "qsv=qs")
		}
		flags := "bicubic"
		if s.Mode == "gaming" {
			flags = "bilinear"
		}
		pix := "nv12"
		if crdStyle(a.Enc) { // libaom/libvpx nhận yuv420p; 4:4:4 (profile 1) khi phiên đã bắt tay ở dạng đó
			pix = crdPix(a.Enc, s)
		}
		if a.Direct {
			graph += ",hwdownload,format=bgra"
		} else {
			graph += fmt.Sprintf(",hwdownload,format=bgra,scale=w=%d:h=%d:flags=%s:out_color_matrix=bt709:out_range=tv,format=%s", w, h, flags, pix)
		}
	}
	if testMode { // hình mẫu thay cho màn hình thật
		args = []string{"-hide_banner", "-nostdin", "-loglevel", "warning"}
		pix := "nv12"
		if crdStyle(a.Enc) {
			pix = crdPix(a.Enc, s)
		}
		graph = fmt.Sprintf("testsrc2=size=%dx%d:rate=%d,realtime,format=%s", w, h, s.FPS, pix)
	}
	graph += "[v]"
	args = append(args, "-filter_complex", graph, "-map", "[v]", "-c:v", a.Enc.Name)
	if a.Safe {
		args = append(args, safeEncoderArgs(a.Enc, s)...)
	} else {
		args = append(args, encoderArgs(a.Enc, s)...)
	}
	args = append(args, "-colorspace", "bt709", "-color_primaries", "bt709", "-color_trc", "bt709", "-color_range", "tv")
	switch s.Codec {
	case "av1", "vp9": // gói RTP cho AV1/VP9 của FFmpeg còn ở mức "experimental"
		args = append(args, "-strict", "experimental")
	case "vp8":
	default:
		args = append(args, "-bsf:v", "dump_extra=freq=keyframe")
	}
	args = append(args, "-an", "-sn", "-flush_packets", "1", "-f", "rtp",
		fmt.Sprintf("rtp://127.0.0.1:%d?pkt_size=1100", port))
	return args
}

// safeEncoderArgs: chỉ bitrate, GOP và tắt B-frame – tham số mà mọi encoder đều hiểu.
func safeEncoderArgs(e Encoder, s StreamSettings) []string {
	if e.Name == "libaom-av1" {
		b := fmt.Sprintf("%dk", s.Kbps)
		return []string{"-usage", "realtime", "-cpu-used", "8", "-lag-in-frames", "0", "-row-mt", "1", "-b:v", b, "-minrate", b, "-maxrate", b, "-g", "10000"}
	}
	if crdStyle(e) {
		b := fmt.Sprintf("%dk", s.Kbps)
		return []string{"-deadline", "realtime", "-cpu-used", "8", "-lag-in-frames", "0", "-b:v", b, "-g", "10000"}
	}
	b := fmt.Sprintf("%dk", s.Kbps)
	args := []string{"-b:v", b, "-maxrate", b, "-bufsize", fmt.Sprintf("%dk", s.Kbps/4+1), "-g", fmt.Sprint(s.FPS * 4), "-bf", "0"}
	if e.Vendor == "cpu" {
		args = append(args, "-preset", "ultrafast", "-tune", "zerolatency", "-pix_fmt", "yuv420p")
	}
	return args
}

// qualityCap: trần chất lượng (mức lượng tử hoá nhỏ nhất). Không có trần, encoder tiêu hết bitrate được cấp kể cả khi hình
// đã nét tới mức mắt không phân biệt được nữa – phí băng thông. Có trần, cảnh đơn giản (màn hình làm việc, cuộn trang, video nhỏ)
// chỉ dùng phần bitrate thật sự cần; cảnh phức tạp vẫn dùng tới mức đã đặt. Chế độ Đồ hoạ để trần cao hơn cho chữ và màu.
func qualityCap(e Encoder, s StreamSettings) int {
	q := map[string]int{"gaming": 21, "balanced": 19, "graphics": 14}[s.Mode]
	if s.ColorAccurate {
		q = min(q, 12)
	}
	if e.Codec == "av1" { // AV1 dùng thang 0–255
		q = q * 4
	}
	return q
}

// vpxArgs: thông số giống hệt bộ mã hoá VP8/VP9 của Chrome Remote Desktop (remoting/codec/webrtc_video_encoder_vpx.cc và
// remoting/protocol/webrtc_video_encoder_wrapper.cc trong Chromium):
//   - CBR, undershoot 100%, overshoot 15%, không bỏ khung ở encoder, không nhìn trước khung (lag 0), realtime
//   - lượng tử hoá trong khoảng 10–50 (kMinQuantizer/kMaxQuantizer)
//   - khung chính gần như chỉ khi trình duyệt xin (kf_max_dist 10000)
//   - VP9: tốc độ 6 (5 khi giữ màu 4:4:4), tune screen, cyclic refresh (aq-mode 3, chính là "top-off": vùng đứng yên được
//     làm nét dần qua các khung sau), noise sensitivity 0, row-mt, số cột tile = log2(số luồng)
//   - VP8: profile realtime, tốc độ nhanh nhất, noise sensitivity 0
func vpxArgs(e Encoder, s StreamSettings, threads int) []string {
	b := fmt.Sprintf("%dk", s.Kbps)
	args := []string{"-deadline", "realtime", "-lag-in-frames", "0", "-b:v", b, "-minrate", b, "-maxrate", b,
		"-bufsize", fmt.Sprintf("%dk", s.Kbps), "-undershoot-pct", "100", "-overshoot-pct", "15", "-drop-threshold", "0",
		"-qmin", crdQMin(s), "-qmax", "50", "-g", "10000", "-keyint_min", "10000", "-noise-sensitivity", "0",
		"-threads", fmt.Sprint(threads)}
	if e.Codec == "vp9" {
		speed := "6"
		if s.c444 {
			speed = "5"
		}
		tiles := 0
		for 1<<(tiles+1) <= threads {
			tiles++
		}
		return append(args, "-cpu-used", speed, "-tune-content", "screen", "-aq-mode", "3", "-row-mt", "1",
			"-tile-columns", fmt.Sprint(tiles), "-frame-parallel", "0", "-error-resilient", "0")
	}
	return append(args, "-cpu-used", "16", "-static-thresh", "0")
}

// crdPix: định dạng điểm ảnh cho bộ mã hoá kiểu Chrome Remote Desktop.
func crdPix(e Encoder, s StreamSettings) string {
	if s.c444 && (e.Codec == "av1" || e.Codec == "vp9") {
		return "yuv444p"
	}
	return "yuv420p"
}

// crdQMin: mức lượng tử hoá nhỏ nhất. Chrome Remote Desktop dùng 10. Ở dạng 4:4:4 (người dùng muốn nét nhất) hạ xuống 4:
// hình đứng yên đạt ~51 dB thay vì ~47 dB, tốn thêm khoảng 40% bitrate lúc đứng yên (vẫn dưới mức bitrate đã chọn).
func crdQMin(s StreamSettings) string {
	if s.c444 {
		return "4"
	}
	return "10"
}

// aomArgs: AV1 bằng libaom với đúng cấu hình của Chrome Remote Desktop (remoting/codec/webrtc_video_encoder_av1.cc):
// realtime, bitrate cố định, lượng tử 10–50, bộ đệm 1 giây (ban đầu/tối ưu 600 ms), under/overshoot 50%, không khung chính
// định kỳ, tốc độ 10, aq-mode 3, nội dung màn hình + bảng màu (palette), CDEF bật, tắt các công cụ chậm không cần cho
// thời gian thực. Riêng chế độ Đồ hoạ dùng tốc độ 9 (nét hơn một chút, tốn CPU hơn).
func aomArgs(s StreamSettings, threads int) []string {
	b := fmt.Sprintf("%dk", s.Kbps)
	// Chia ô như CRD: log2(số luồng) chia đều cho cột và hàng (cột trước).
	lt := 0
	for 1<<(lt+1) <= threads {
		lt++
	}
	cols := (lt + 1) / 2
	rows := lt - cols
	speed := "10"
	if s.Mode == "graphics" {
		speed = "9"
	}
	params := "cpu-used=" + speed + ":tune-content=screen:enable-tpl-model=0:deltaq-mode=0:enable-order-hint=0:enable-warped-motion=0" +
		":enable-qm=0:max-reference-frames=3:cdf-update-mode=2"
	if threads > 4 {
		params += ":sb-size=64"
	}
	return []string{"-usage", "realtime", "-lag-in-frames", "0", "-b:v", b, "-minrate", b, "-maxrate", b,
		"-bufsize", b, "-rc_init_occupancy", fmt.Sprintf("%dk", s.Kbps*6/10), "-undershoot-pct", "50", "-overshoot-pct", "50",
		"-qmin", crdQMin(s), "-qmax", "50", "-g", "10000", "-aq-mode", "3", "-row-mt", "1", "-threads", fmt.Sprint(threads),
		"-tile-columns", fmt.Sprint(cols), "-tile-rows", fmt.Sprint(rows),
		"-enable-palette", "1", "-enable-intrabc", "0", "-enable-cdef", "1", "-enable-global-motion", "0", "-enable-obmc", "0",
		"-enable-ref-frame-mvs", "0", "-enable-rect-partitions", "0", "-enable-restoration", "0", "-enable-cfl-intra", "0",
		"-enable-smooth-intra", "0", "-enable-angle-delta", "0", "-enable-filter-intra", "0", "-enable-paeth-intra", "0",
		"-enable-smooth-interintra", "0", "-enable-tx64", "0", "-use-intra-default-tx-only", "1",
		"-aom-params", params}
}

// vpxThreads: giống GetEncoderThreadCount của Chrome Remote Desktop – theo số nhân CPU, tối đa 8 (16 khi ảnh rất rộng).
func vpxThreads(w int) int {
	n := runtime.NumCPU()
	limit := 8
	if w >= 3840 {
		limit = 16
	}
	return max(1, min(n, limit))
}

func encoderArgs(e Encoder, s StreamSettings) []string {
	kbps := s.Kbps
	if e.Codec == "h264" && !s.exact {
		kbps = kbps * 13 / 10 // H.264 cần nhiều bitrate hơn để đạt cùng chất lượng
	}
	b := fmt.Sprintf("%dk", kbps)
	// Bộ đệm VBV nhỏ (~2 khung hình) giúp khung hình không dồn cục → độ trễ thấp và đều.
	vbvFrames := 2
	if s.Mode == "graphics" {
		vbvFrames = s.FPS / 4 // đồ hoạ: cho phép khung I lớn hơn để chữ và nét mảnh sắc hơn
	}
	if s.Smooth {
		// Bitrate thấp: cho phép khung hình lớn gấp ~5 lần bình quân để cảnh thay đổi nhiều không bị vỡ khối,
		// nhưng không quá lớn (khung quá lớn truyền lâu → trình duyệt tự tăng bộ đệm → trễ).
		vbvFrames = max(vbvFrames, 5)
	}
	buf := fmt.Sprintf("%dk", kbps*vbvFrames/s.FPS+1)
	gop := fmt.Sprint(s.FPS * 4)
	rate := []string{"-b:v", b, "-maxrate", b, "-bufsize", buf, "-g", gop}
	if q := qualityCap(e, s); q > 0 {
		rate = append(rate, "-qmin", fmt.Sprint(q))
	}

	if e.Name == "libaom-av1" {
		return aomArgs(s, vpxThreads(s.MaxW))
	}
	if crdStyle(e) {
		return vpxArgs(e, s, vpxThreads(s.MaxW))
	}
	switch e.Vendor {
	case "nvidia":
		args := []string{"-rc", "cbr", "-bf", "0", "-delay", "0"}
		if e.Codec != "av1" {
			args = append(args, "-forced-idr", "1")
		}
		switch s.Mode {
		case "gaming":
			args = append(args, "-preset", "p1", "-tune", "ull", "-zerolatency", "1")
		case "balanced":
			args = append(args, "-preset", "p4", "-tune", "ll", "-zerolatency", "1", "-spatial-aq", "1")
		default:
			args = append(args, "-preset", "p6", "-tune", "ll", "-spatial-aq", "1")
			if e.Codec != "av1" {
				args = append(args, "-aq-strength", "10")
			}
		}
		if e.Codec == "h264" {
			args = append(args, "-profile:v", "high")
		} else if e.Codec == "h265" {
			args = append(args, "-profile:v", "main")
		}
		return append(args, rate...)
	case "intel":
		preset := map[string]string{"gaming": "veryfast", "balanced": "faster", "graphics": "medium"}[s.Mode]
		args := []string{"-preset", preset, "-async_depth", "1", "-low_delay_brc", "1", "-bf", "0"}
		if e.Codec == "h264" {
			args = append(args, "-look_ahead", "0", "-profile:v", "high")
		}
		return append(args, rate...)
	case "amd":
		usage := "ultralowlatency"
		if e.Codec == "av1" || s.Mode == "graphics" {
			usage = "lowlatency"
		}
		quality := map[string]string{"gaming": "speed", "balanced": "balanced", "graphics": "quality"}[s.Mode]
		args := []string{"-usage", usage, "-quality", quality, "-rc", "cbr"}
		if e.Codec != "av1" {
			args = append(args, "-header_insertion_mode", "idr")
		}
		if e.Codec == "h264" {
			args = append(args, "-bf", "0", "-profile:v", "high")
		}
		return append(args, rate...)
	default: // libx264
		preset := map[string]string{"gaming": "ultrafast", "balanced": "superfast", "graphics": "veryfast"}[s.Mode]
		return append([]string{"-preset", preset, "-tune", "zerolatency", "-x264-params",
			"scenecut=0:sliced-threads=1", "-pix_fmt", "yuv420p"}, rate...)
	}
}

// ---------- Tiến trình FFmpeg + nhận gói RTP ----------

// rtpRewriter giữ số thứ tự/timestamp liên tục khi encoder khởi động lại (đổi màn hình, đổi chất lượng).
type rtpRewriter struct {
	inited  bool
	ssrc    uint32
	seqOff  uint16
	tsOff   uint32
	lastSeq uint16
	lastTS  uint32
	gapTS   uint32    // khoảng cách tối thiểu (một khung hình)
	rate    uint32    // tần số đồng hồ RTP (90000 cho video, 48000 cho Opus)
	lastAt  time.Time // lúc nhận gói gần nhất
}

func (r *rtpRewriter) apply(p *rtp.Packet, now time.Time) {
	switch {
	case !r.inited:
		r.inited, r.ssrc = true, p.SSRC
	case p.SSRC != r.ssrc:
		// Encoder vừa khởi động lại. Timestamp phải nhảy đúng bằng thời gian thật đã trôi qua;
		// nếu không, trình duyệt tưởng các khung hình mới "đến trễ" và tự tăng bộ đệm hiển thị.
		gap := r.gapTS
		if r.rate > 0 && !r.lastAt.IsZero() {
			if real := uint32(now.Sub(r.lastAt).Seconds() * float64(r.rate)); real > gap {
				gap = real
			}
		}
		r.ssrc = p.SSRC
		r.seqOff = r.lastSeq + 1 - p.SequenceNumber
		r.tsOff = r.lastTS + gap - p.Timestamp
	}
	p.SequenceNumber += r.seqOff
	p.Timestamp += r.tsOff
	r.lastSeq, r.lastTS, r.lastAt = p.SequenceNumber, p.Timestamp, now
}

// MediaPipe chạy một tiến trình FFmpeg và chuyển các gói RTP nó phát ra cho WebRTC.
//
// Đổi encoder KHÔNG gián đoạn: Start chạy tiến trình mới trong lúc tiến trình cũ vẫn phát hình. Gói đầu tiên của tiến
// trình mới (nhận ra nhờ mã nguồn SSRC khác) là khung hình chính; từ đó chuyển hẳn sang luồng mới và tắt tiến trình cũ.
// Nhờ vậy đổi bitrate/độ phân giải/màn hình hay xin lại khung hình chính không còn làm hình đứng 0,5–1 giây.
type MediaPipe struct {
	name     string
	ff       string
	conn     *net.UDPConn
	onPacket func(*rtp.Packet)
	logf     func(string, ...any)
	rw       rtpRewriter

	mu      sync.Mutex
	cmd     child // tiến trình đang phát
	next    child // tiến trình mới đang khởi động (chưa có gói nào)
	gen     int64
	lastPkt atomic.Int64 // unix nano của gói gần nhất
	closed  bool
	stderr  []string

	curSSRC, oldSSRC uint32       // chỉ readLoop dùng
	hasSSRC          bool         // chỉ readLoop dùng
	switches         atomic.Int64 // số lần chuyển sang luồng (SSRC) mới

	boostLogged bool
	onDesk      bool // tiến trình này chụp màn hình → cần chạy trên desktop đang hiển thị
	deskWarned  bool
}

func newMediaPipe(name, ff string, gapTS, rate uint32, onPacket func(*rtp.Packet), logf func(string, ...any)) (*MediaPipe, error) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return nil, err
	}
	conn.SetReadBuffer(8 << 20)
	m := &MediaPipe{name: name, ff: ff, conn: conn, onPacket: onPacket, logf: logf}
	m.rw.gapTS, m.rw.rate = gapTS, rate
	go m.readLoop()
	return m, nil
}

func (m *MediaPipe) Port() int { return m.conn.LocalAddr().(*net.UDPAddr).Port }

func (m *MediaPipe) readLoop() {
	buf := make([]byte, 1600)
	for {
		n, _, err := m.conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		var p rtp.Packet
		if p.Unmarshal(buf[:n]) != nil || p.PayloadType >= 72 && p.PayloadType <= 76 { // bỏ qua RTCP
			continue
		}
		switch {
		case !m.hasSSRC:
			m.hasSSRC, m.curSSRC = true, p.SSRC
			m.switches.Add(1)
		case p.SSRC == m.curSSRC:
		case p.SSRC == m.oldSSRC:
			continue // gói còn sót của tiến trình cũ sau khi đã chuyển sang luồng mới
		default: // tiến trình mới bắt đầu phát → chuyển sang nó, tắt tiến trình cũ
			m.oldSSRC, m.curSSRC = m.curSSRC, p.SSRC
			m.switches.Add(1)
			m.mu.Lock()
			if m.next != nil {
				old := m.cmd
				m.cmd, m.next = m.next, nil
				if old != nil {
					old.Kill()
				}
			}
			m.mu.Unlock()
		}
		now := time.Now()
		m.lastPkt.Store(now.UnixNano())
		m.rw.apply(&p, now)
		m.onPacket(&p)
	}
}

// child: một tiến trình FFmpeg đang chạy – tạo bằng os/exec, hoặc tạo thẳng trên desktop đang hiển thị (chế độ dịch vụ).
type child interface {
	Pid() int
	Kill()
	Wait() error
	Exited() bool
}

type execChild struct{ c *exec.Cmd }

func (e *execChild) Pid() int { return e.c.Process.Pid }
func (e *execChild) Kill() {
	if e.c.Process != nil {
		e.c.Process.Kill()
	}
}
func (e *execChild) Wait() error  { return e.c.Wait() }
func (e *execChild) Exited() bool { return e.c.ProcessState != nil }

type deskChild struct{ *platform.DeskProc }

func (d deskChild) Pid() int { return d.DeskProc.Pid }

// spawn chạy FFmpeg. Chế độ dịch vụ: tiến trình chụp màn hình phải nằm trên đúng desktop đang hiển thị (màn hình làm việc,
// màn hình khoá hay hộp thoại xin quyền) thì mới chụp được hình của nó → tạo thẳng trên desktop đó, và không để Windows
// đổi con trỏ chuột sang vòng xoay "đang mở ứng dụng". Không được thì quay về cách cũ (tự gọi lại taildesk.exe -ondesk).
func (m *MediaPipe) spawn(args []string, stdin io.Reader) (child, io.ReadCloser, error) {
	cmd := exec.Command(m.ff, args...)
	if m.onDesk && platform.DesktopFollowing() {
		if desk, ok := platform.InputDesktop(); ok && desk != "" {
			if stdin == nil {
				p, err := platform.StartOnDesktop(desk, m.ff, args)
				if err == nil {
					return deskChild{p}, p.Stderr, nil
				}
				if !m.deskWarned {
					m.deskWarned = true
					m.logf("%s: không chạy thẳng FFmpeg trên desktop %s được (%v) – dùng cách cũ", m.name, desk, err)
				}
			}
			self, _ := os.Executable()
			cmd = exec.Command(self, append([]string{"-ondesk", desk, m.ff}, args...)...)
		}
	}
	platform.ConfigureCmd(cmd)
	cmd.Stdin = stdin
	errPipe, _ := cmd.StderrPipe()
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	return &execChild{cmd}, errPipe, nil
}

// Start chạy FFmpeg với tham số cho trước; stdin (nếu có) dùng cho âm thanh.
// Tiến trình đang chạy (nếu có) tiếp tục phát cho tới khi tiến trình mới ra gói đầu tiên.
// Trả lỗi nếu sau `wait` tiến trình mới vẫn chưa có gói RTP nào (khi đó tiến trình cũ vẫn được giữ).
func (m *MediaPipe) Start(args []string, stdin io.Reader, wait time.Duration) error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return errors.New("đã đóng")
	}
	if m.next != nil { // lần khởi động trước còn dang dở
		m.next.Kill()
		m.next = nil
	}
	if m.cmd != nil && m.cmd.Exited() { // tiến trình cũ đã tự dừng
		m.cmd = nil
	}
	m.gen++
	gen := m.gen
	m.stderr = nil
	cmd, errPipe, err := m.spawn(args, stdin)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	platform.AttachKillJob(cmd.Pid())
	if r := platform.BoostChild(cmd.Pid()); r != "" && !m.boostLogged {
		m.boostLogged = true
		m.logf("Ưu tiên %s: CPU cao, %s", m.name, r)
	}
	if m.cmd == nil {
		m.cmd = cmd // không có tiến trình cũ: đây là tiến trình đang phát
	} else {
		m.next = cmd
	}
	switched := m.switches.Load()
	m.mu.Unlock()

	go func() {
		sc := bufio.NewScanner(errPipe)
		for sc.Scan() {
			line := sc.Text()
			m.mu.Lock()
			if m.gen == gen && len(m.stderr) < 30 {
				m.stderr = append(m.stderr, line)
			}
			m.mu.Unlock()
		}
		if _, direct := cmd.(deskChild); direct {
			errPipe.Close() // với os/exec, Wait tự đóng
		}
	}()
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	// abandon: tiến trình mới không dùng được → bỏ nó, giữ nguyên tiến trình cũ (nếu còn).
	abandon := func() {
		m.mu.Lock()
		if m.next == cmd {
			m.next = nil
		} else if m.cmd == cmd {
			m.cmd = nil
		}
		m.mu.Unlock()
		cmd.Kill()
	}

	startedAt := time.Now().UnixNano()
	deadline := time.After(wait)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err := <-exited:
			abandon()
			return fmt.Errorf("FFmpeg dừng: %v – %s", err, m.lastErr())
		case <-deadline:
			abandon()
			return fmt.Errorf("FFmpeg không xuất hình sau %v – %s", wait, m.lastErr())
		case <-tick.C:
			m.mu.Lock()
			playing := m.cmd == cmd
			m.mu.Unlock()
			// Đang phát = readLoop đã chuyển sang luồng của tiến trình này (hoặc nó là tiến trình đầu tiên và đã có gói).
			if playing && (m.switches.Load() != switched || m.lastPkt.Load() > startedAt) {
				go func() {
					err := <-exited
					m.mu.Lock()
					same := m.gen == gen && !m.closed && m.cmd == cmd
					m.mu.Unlock()
					if same {
						m.logf("%s: FFmpeg dừng bất ngờ (%v) – %s", m.name, err, m.lastErr())
					}
				}()
				return nil
			}
		}
	}
}

func (m *MediaPipe) lastErr() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return strings.Join(m.stderr, " | ")
}

// Running cho biết FFmpeg có còn chạy và còn phát gói không.
func (m *MediaPipe) Healthy(maxSilence time.Duration) bool {
	m.mu.Lock()
	running := m.cmd != nil && !m.cmd.Exited()
	m.mu.Unlock()
	return running && time.Since(time.Unix(0, m.lastPkt.Load())) < maxSilence
}

func (m *MediaPipe) Stop() {
	m.mu.Lock()
	cmd, next := m.cmd, m.next
	m.cmd, m.next = nil, nil
	m.gen++
	m.mu.Unlock()
	for _, c := range []child{cmd, next} {
		if c != nil {
			c.Kill()
		}
	}
}

func (m *MediaPipe) Close() {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	m.Stop()
	m.conn.Close()
}

// ---------- Âm thanh ----------

// runAudio thu âm thanh hệ thống (WASAPI loopback) → FFmpeg Opus độ trễ thấp → RTP.
func runAudio(ctx context.Context, pipe *MediaPipe, kbps int, logf func(string, ...any)) {
	for ctx.Err() == nil {
		err := platform.CaptureLoopback(ctx, func(f platform.AudioFormat) (io.Writer, error) {
			pr, pw := io.Pipe()
			args := []string{"-hide_banner", "-loglevel", "warning",
				"-probesize", "32", "-analyzeduration", "0", "-fflags", "nobuffer", // không đợi dò dữ liệu → âm thanh ra ngay
				"-f", f.FFmpegFormat(), "-ar", fmt.Sprint(f.SampleRate), "-ac", fmt.Sprint(f.Channels), "-i", "pipe:0",
				"-af", "aresample=48000:async=1", "-ac", "2",
				"-c:a", "libopus", "-application", "lowdelay", "-frame_duration", "10", "-b:a", fmt.Sprintf("%dk", kbps),
				"-flush_packets", "1", "-f", "rtp", fmt.Sprintf("rtp://127.0.0.1:%d?pkt_size=1100", pipe.Port())}
			go func() {
				if err := pipe.Start(args, pr, 30*time.Second); err != nil && ctx.Err() == nil {
					logf("Âm thanh: %v", err)
				}
			}()
			go func() { <-ctx.Done(); pw.Close() }()
			return pw, nil
		})
		pipe.Stop()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			logf("Âm thanh: %v – thử lại sau 3 giây", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
	}
}
