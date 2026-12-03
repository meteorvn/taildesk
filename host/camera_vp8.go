package main

import (
	"context"
	"encoding/binary"
	"io"
	"os/exec"
	"sync/atomic"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp/codecs"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media/samplebuilder"

	"taildesk/host/internal/platform"
)

// Đường camera mới (từ 1.4.0). Trước đây gói RTP từ thiết bị được chuyển nguyên cho FFmpeg: gói tới trễ/lệch thứ tự
// hoặc mất một gói là FFmpeg giải mã ra hình vỡ rồi đứng tới khung hình chính kế tiếp → hình giật dù để độ phân giải thấp.
// Giờ máy host tự ghép từng khung hình VP8 hoàn chỉnh, đúng thứ tự (chờ gói gửi lại trong một khoảng ngắn); khung nào
// không ghép đủ thì bỏ hẳn và xin ngay khung hình chính mới, rồi mới đưa cho FFmpeg dưới dạng một luồng IVF liền mạch.

type camFrame struct {
	data []byte
	pts  uint32
	key  bool
}

// vp8KeySize đọc kích thước ảnh từ một khung hình chính VP8.
func vp8KeySize(b []byte) (w, h int, ok bool) {
	if len(b) < 10 || b[0]&1 != 0 || b[3] != 0x9d || b[4] != 0x01 || b[5] != 0x2a {
		return 0, 0, false
	}
	return int(binary.LittleEndian.Uint16(b[6:8]) & 0x3fff), int(binary.LittleEndian.Uint16(b[8:10]) & 0x3fff), true
}

func ivfHeader(w, h int) []byte {
	b := make([]byte, 32)
	copy(b, "DKIF")
	binary.LittleEndian.PutUint16(b[6:], 32)
	copy(b[8:], "VP80")
	binary.LittleEndian.PutUint16(b[12:], uint16(w))
	binary.LittleEndian.PutUint16(b[14:], uint16(h))
	binary.LittleEndian.PutUint32(b[16:], 90000) // đơn vị thời gian = 1/90000 giây (như RTP)
	binary.LittleEndian.PutUint32(b[20:], 1)
	return b
}

func ivfFrame(f camFrame, pts uint64) []byte {
	b := make([]byte, 12+len(f.data))
	binary.LittleEndian.PutUint32(b, uint32(len(f.data)))
	binary.LittleEndian.PutUint64(b[4:], pts)
	copy(b[12:], f.data)
	return b
}

// camAssemble đọc RTP từ track và phát ra các khung hình VP8 giải mã được (không bao giờ phát khung phụ thuộc
// vào một khung đã mất).
func (s *Session) camAssemble(ctx context.Context, track *webrtc.TrackRemote, out chan<- camFrame, wantKey *atomic.Bool) {
	defer close(out)
	// Chờ tối đa ~120 gói (vài khung hình) cho gói đến trễ hoặc được gửi lại trước khi coi là mất.
	sb := samplebuilder.New(120, &codecs.VP8Packet{}, 90000)
	lastPLI := time.Time{}
	pli := func() {
		if time.Since(lastPLI) > 400*time.Millisecond {
			lastPLI = time.Now()
			s.pc.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: uint32(track.SSRC())}})
		}
	}
	needKey := true
	for ctx.Err() == nil {
		pkt, _, err := track.ReadRTP()
		if err != nil {
			return
		}
		sb.Push(pkt)
		for {
			smp := sb.Pop()
			if smp == nil {
				break
			}
			if len(smp.Data) == 0 {
				continue
			}
			key := smp.Data[0]&1 == 0
			if smp.PrevDroppedPackets > 0 || wantKey.Swap(false) {
				needKey = true
				s.min.camLost.Add(1)
			}
			if needKey && !key {
				pli()
				continue
			}
			needKey = false
			select {
			case out <- camFrame{data: smp.Data, pts: smp.PacketTimestamp, key: key}:
			default: // bộ giải mã nghẽn → bỏ khung này, bắt đầu lại từ khung hình chính
				needKey = true
				pli()
			}
		}
	}
}

func (s *Session) runCameraVP8(ctx context.Context, track *webrtc.TrackRemote, vf string, pump func(io.Reader) int) {
	frames := make(chan camFrame, 30)
	var wantKey atomic.Bool
	go s.camAssemble(ctx, track, frames, &wantKey)
	var pending *camFrame
	for attempt := 0; attempt < 6 && ctx.Err() == nil; attempt++ {
		// Chờ khung hình chính đầu tiên để biết kích thước ảnh.
		for pending == nil || !pending.key {
			select {
			case <-ctx.Done():
				return
			case f, ok := <-frames:
				if !ok {
					return
				}
				pending = &f
			}
		}
		w, h, ok := vp8KeySize(pending.data)
		if !ok {
			pending = nil
			wantKey.Store(true)
			continue
		}
		args := []string{"-hide_banner", "-loglevel", "error", "-fflags", "nobuffer", "-flags", "low_delay",
			"-probesize", "32", "-analyzeduration", "0", "-threads", "1", "-f", "ivf", "-i", "pipe:0",
			"-vf", vf, "-fps_mode", "passthrough", "-f", "rawvideo", "pipe:1"}
		cmd := exec.CommandContext(ctx, s.app.ffmpeg, args...)
		platform.ConfigureCmd(cmd)
		errBuf := &tailBuffer{}
		cmd.Stderr = errBuf
		in, err1 := cmd.StdinPipe()
		out, err2 := cmd.StdoutPipe()
		if err1 != nil || err2 != nil || cmd.Start() != nil {
			s.setMediaErr("video", "không chạy được FFmpeg để giải mã hình từ camera")
			s.mediaInfo("camera", "không chạy được FFmpeg để giải mã camera")
			return
		}
		platform.AttachKillJob(cmd.Process.Pid)
		stop := make(chan struct{})
		go func(f camFrame) { // ghi các khung hình vào FFmpeg
			defer in.Close()
			base := f.pts
			if _, err := in.Write(ivfHeader(w, h)); err != nil {
				return
			}
			for {
				if _, err := in.Write(ivfFrame(f, uint64(f.pts-base))); err != nil {
					return
				}
				select {
				case <-stop:
					return
				case <-ctx.Done():
					return
				case nf, ok := <-frames:
					if !ok {
						return
					}
					f = nf
				}
			}
		}(*pending)
		got := pump(out)
		close(stop)
		cmd.Process.Kill()
		cmd.Wait()
		if ctx.Err() != nil {
			return
		}
		pending = nil
		wantKey.Store(true)
		s.app.logf("Bộ giải mã hình camera dừng sau %d khung hình (%s) – chạy lại", got, errBuf.String())
		if got > 0 {
			attempt = 0
		} else if attempt >= 2 {
			s.setMediaErr("video", "máy tính không giải mã được hình từ camera: "+errBuf.String())
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
}
