package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"taildesk/host/internal/platform"
)

// Encoder là một bộ mã hoá FFmpeg chạy được trên máy này.
type Encoder struct {
	Name   string `json:"name"`   // ví dụ hevc_nvenc
	Codec  string `json:"codec"`  // h264 | h265 | av1 | vp9 | vp8
	Vendor string `json:"vendor"` // nvidia | intel | amd | cpu
}

var encoderCandidates = []Encoder{
	{"av1_nvenc", "av1", "nvidia"}, {"hevc_nvenc", "h265", "nvidia"}, {"h264_nvenc", "h264", "nvidia"},
	{"av1_qsv", "av1", "intel"}, {"hevc_qsv", "h265", "intel"}, {"h264_qsv", "h264", "intel"},
	{"av1_amf", "av1", "amd"}, {"hevc_amf", "h265", "amd"}, {"h264_amf", "h264", "amd"},
	{"libx264", "h264", "cpu"},
	// Kiểu Chrome Remote Desktop: AV1/VP9/VP8 mã hoá bằng CPU (libaom, libvpx). Trình duyệt giải mã các codec này bằng phần
	// mềm, trả khung ngay – tránh được bộ giải mã phần cứng giữ lại vài khung trên một số máy ARM (vd Lenovo Duet 5).
	// AV1 có công cụ riêng cho nội dung màn hình (bảng màu) nên chữ nét ngay từ khung đầu với bitrate chỉ bằng 1/3–1/4.
	{"libaom-av1", "av1", "cpu"},
	{"libvpx-vp9", "vp9", "cpu"}, {"libvpx", "vp8", "cpu"},
}

// crdStyle: bộ mã hoá chạy theo kiểu Chrome Remote Desktop (CPU, bitrate cố định, không phát khung chính định kỳ).
func crdStyle(e Encoder) bool { return e.Vendor == "cpu" && e.Codec != "h264" }

// encoderSig: dấu nhận biết của lần dò encoder – đổi bản FFmpeg hoặc TailDesk biết thêm encoder mới thì phải dò lại.
func encoderSig(ffver string) string {
	names := make([]string, len(encoderCandidates))
	for i, e := range encoderCandidates {
		names[i] = e.Name
	}
	return ffver + "#" + strings.Join(names, ",")
}

// findFFmpeg tìm ffmpeg.exe: cài đặt riêng → cạnh file chạy → PATH.
func findFFmpeg(cfgPath string) string {
	if cfgPath != "" {
		if _, err := os.Stat(cfgPath); err == nil {
			return cfgPath
		}
	}
	exe, _ := os.Executable()
	dir := filepath.Dir(exe)
	for _, p := range []string{
		filepath.Join(dir, "ffmpeg", "bin", "ffmpeg.exe"),
		filepath.Join(dir, "ffmpeg", "ffmpeg.exe"),
		filepath.Join(dir, "ffmpeg.exe"),
	} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	if p, err := exec.LookPath("ffmpeg"); err == nil {
		return p
	}
	return ""
}

var verRe = regexp.MustCompile(`ffmpeg version (\S+)`)

func ffmpegVersion(ff string) string {
	if ff == "" {
		return ""
	}
	cmd := exec.Command(ff, "-hide_banner", "-version")
	platform.ConfigureCmd(cmd)
	out, _ := cmd.Output()
	if m := verRe.FindSubmatch(out); m != nil {
		return string(m[1])
	}
	return ""
}

// probeEncoders thử mã hoá vài khung hình nhỏ qua RTP với từng encoder để biết encoder nào thật sự chạy.
func probeEncoders(ff string, logf func(string, ...any)) []Encoder {
	if ff == "" {
		return nil
	}
	sink, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return nil
	}
	defer sink.Close()
	go func() {
		buf := make([]byte, 2048)
		for {
			if _, _, err := sink.ReadFrom(buf); err != nil {
				return
			}
		}
	}()
	port := sink.LocalAddr().(*net.UDPAddr).Port

	var mu sync.Mutex
	var ok []Encoder
	var wg sync.WaitGroup
	sem := make(chan struct{}, 3)
	for _, e := range encoderCandidates {
		wg.Add(1)
		go func(e Encoder) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			args := []string{"-hide_banner", "-nostdin", "-loglevel", "error"}
			if e.Vendor == "intel" {
				args = append(args, "-init_hw_device", "qsv=qs")
			}
			pix := "nv12"
			if crdStyle(e) {
				pix = "yuv420p"
			}
			args = append(args, "-f", "lavfi", "-i", "color=c=gray:s=640x360:r=30", "-frames:v", "5",
				"-vf", "format="+pix, "-c:v", e.Name, "-b:v", "2M")
			switch e.Name {
			case "libaom-av1":
				args = append(args, "-usage", "realtime", "-cpu-used", "8")
			case "libvpx-vp9", "libvpx":
				args = append(args, "-deadline", "realtime", "-cpu-used", "8")
			}
			if e.Codec == "av1" || e.Codec == "vp9" {
				args = append(args, "-strict", "experimental")
			}
			args = append(args, "-f", "rtp", fmt.Sprintf("rtp://127.0.0.1:%d?pkt_size=1100", port))
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, ff, args...)
			platform.ConfigureCmd(cmd)
			out, err := cmd.CombinedOutput()
			if err == nil {
				mu.Lock()
				ok = append(ok, e)
				mu.Unlock()
				logf("Encoder %s: dùng được", e.Name)
			} else {
				msg := firstLine(string(out))
				logf("Encoder %s: không dùng được (%s)", e.Name, msg)
				if strings.Contains(msg, "nvenc API version") {
					logf("→ Driver NVIDIA quá cũ so với FFmpeg. Hãy cập nhật driver NVIDIA (GeForce Experience / NVIDIA App) rồi bấm \"Dò lại\" trong TailDesk.")
				}
			}
		}(e)
	}
	wg.Wait()
	// giữ đúng thứ tự ưu tiên
	var sorted []Encoder
	for _, c := range encoderCandidates {
		for _, e := range ok {
			if e.Name == c.Name {
				sorted = append(sorted, e)
			}
		}
	}
	return sorted
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i > 0 {
		s = s[:i]
	}
	if len(s) > 160 {
		s = s[:160]
	}
	return s
}

// codecsAvailable trả về các codec mà host mã hoá được, theo thứ tự tốt nhất.
func codecsAvailable(encs []Encoder) []string {
	seen := map[string]bool{}
	var out []string
	for _, want := range []string{"h265", "av1", "h264", "vp9", "vp8"} {
		for _, e := range encs {
			if e.Codec == want && !seen[want] {
				seen[want] = true
				out = append(out, want)
			}
		}
	}
	return out
}

// encoderPlan liệt kê các cách mã hoá thử lần lượt cho một codec + màn hình.
// Ưu tiên GPU đang nối với màn hình đó (không phải copy khung hình qua RAM). soft = chỉ dùng bộ mã hoá CPU nếu có.
func encoderPlan(encs []Encoder, codec string, mon platform.Monitor, soft bool) []Encoder {
	var same, other, cpu []Encoder
	for _, e := range encs {
		if e.Codec != codec {
			continue
		}
		switch {
		case e.Vendor == "cpu":
			cpu = append(cpu, e)
		case e.Vendor == mon.Vendor:
			same = append(same, e)
		default:
			other = append(other, e)
		}
	}
	if soft && len(cpu) > 0 { // người dùng chọn mã hoá bằng CPU (kiểu Chrome Remote Desktop)
		return cpu
	}
	return append(append(same, other...), cpu...)
}
