package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
	port, err := freeUDPPort()
	if err != nil {
		return
	}
	sdpPath, err := writeSDP(kind, port, codec)
	if err != nil {
		return
	}
	defer os.Remove(sdpPath)
	in := []string{"-hide_banner", "-nostdin", "-loglevel", "error", "-protocol_whitelist", "file,udp,rtp",
		"-fflags", "nobuffer", "-flags", "low_delay", "-reorder_queue_size", "0", "-i", sdpPath}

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
	s.mu.Lock()
	if s.cam == nil {
		cam, err := platform.NewVirtualCamera(camW, camH, 30)
		if err != nil {
			s.mu.Unlock()
			s.mediaInfo("camera", err.Error())
			forwardRTP(ctx, track, 9) // vẫn đọc hết gói để không nghẽn
			return
		}
		s.cam = cam
	}
	cam := s.cam
	s.mu.Unlock()

	args := append(in,
		"-vf", fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2,format=bgr24", camW, camH, camW, camH),
		"-fps_mode", "passthrough", "-f", "rawvideo", "pipe:1")
	cmd := exec.CommandContext(ctx, s.app.ffmpeg, args...)
	platform.ConfigureCmd(cmd)
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		s.mediaInfo("camera", "không chạy được FFmpeg để giải mã camera")
		return
	}
	platform.AttachKillJob(cmd.Process.Pid)
	go forwardRTP(ctx, track, port)
	s.mediaInfo("camera", "ok")
	frame := make([]byte, camW*camH*3)
	for {
		if _, err := io.ReadFull(out, frame); err != nil {
			break
		}
		cam.Send(frame)
	}
	cmd.Wait()
}

func (s *Session) runMic(ctx context.Context, track *webrtc.TrackRemote, port int, in []string) {
	go forwardRTP(ctx, track, port)
	err := platform.PlayToDevice(ctx, platform.VirtualMicNames, func(f platform.AudioFormat, dev string) (io.Reader, error) {
		args := append(in, "-f", f.FFmpegFormat(), "-ar", fmt.Sprint(f.SampleRate), "-ac", fmt.Sprint(f.Channels), "pipe:1")
		cmd := exec.CommandContext(ctx, s.app.ffmpeg, args...)
		platform.ConfigureCmd(cmd)
		out, err := cmd.StdoutPipe()
		if err != nil {
			return nil, err
		}
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		platform.AttachKillJob(cmd.Process.Pid)
		go cmd.Wait()
		s.mediaInfo("mic", "ok:"+dev)
		return out, nil
	})
	if err != nil && ctx.Err() == nil {
		s.mediaInfo("mic", err.Error())
		<-ctx.Done()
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
	dir := filepath.Dir(exe)
	exists := func(n string) bool { _, err := os.Stat(filepath.Join(dir, n)); return err == nil }
	return map[string]bool{
		"gamepad":    exists("ViGEmClient.dll"),
		"virtualCam": exists("softcam.dll"),
		"virtualMic": platform.HasVirtualMic(),
	}
}
