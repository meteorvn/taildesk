// Kiểm thử cách dựng lệnh FFmpeg và chọn codec.
package main

import (
	"strings"
	"testing"
	"time"

	"github.com/pion/rtp"

	"taildesk/host/internal/platform"
)

func TestArgs(t *testing.T) {
	encs := []Encoder{{"hevc_nvenc", "h265", "nvidia"}, {"hevc_qsv", "h265", "intel"}, {"h264_nvenc", "h264", "nvidia"}, {"libx264", "h264", "cpu"}, {"av1_nvenc", "av1", "nvidia"}}
	mon := platform.Monitor{Adapter: 1, Output: 0, W: 2560, H: 1440, Vendor: "nvidia", Name: "M1"}
	s := StreamSettings{Codec: "h265", FPS: 60, Kbps: 30000, Mode: "gaming"}
	for _, a := range videoPlan(encs, s, mon) {
		t.Log(a.String())
	}
	t.Log(strings.Join(buildVideoArgs(videoPlan(encs, s, mon)[0], mon, s, 5000), " "))
	s2 := s
	s2.MaxW, s2.MaxH = 1920, 1080
	p2 := videoPlan(encs, s2, mon)
	t.Log("scaled:", p2[0])
	t.Log(strings.Join(buildVideoArgs(p2[0], mon, s2, 5000), " "))
	imon := mon
	imon.Vendor = "intel"
	t.Log(strings.Join(buildVideoArgs(videoAttempt{Enc: encs[1], ZeroCopy: true}, imon, s2, 5000), " "))
	amf := Encoder{"hevc_amf", "h265", "amd"}
	cross := strings.Join(buildVideoArgs(videoAttempt{Enc: amf}, mon, s, 5000), " ")
	t.Log("NVIDIA màn hình + AMD mã hoá:", cross)
	if !strings.Contains(cross, "d3d11va=d3d_b:1") {
		t.Fatal("thiếu thiết bị d3d11 thứ hai")
	}
	// Chế độ game + AMD mã hoá cho màn hình NVIDIA: thử đưa thẳng BGRA trước, rồi mới tới đổi màu bằng CPU.
	gp := videoPlan([]Encoder{amf}, s, mon)
	if len(gp) != 3 || !gp[0].Direct || gp[1].Direct {
		t.Fatalf("kế hoạch sai: %v", gp)
	}
	direct := strings.Join(buildVideoArgs(gp[0], mon, s, 5000), " ")
	if strings.Contains(direct, "scale=") || !strings.Contains(direct, "hwdownload,format=bgra[v]") {
		t.Fatal("đường BGRA trực tiếp không được có bước scale: " + direct)
	}
	// Timestamp sau khi encoder khởi động lại phải nhảy theo thời gian thật.
	rw := rtpRewriter{gapTS: 1500, rate: 90000}
	t0 := time.Unix(100, 0)
	pk1 := &rtp.Packet{Header: rtp.Header{SSRC: 1, SequenceNumber: 10, Timestamp: 5000}}
	rw.apply(pk1, t0)
	pk2 := &rtp.Packet{Header: rtp.Header{SSRC: 2, SequenceNumber: 700, Timestamp: 99}}
	rw.apply(pk2, t0.Add(time.Second))
	if pk2.SequenceNumber != 11 || pk2.Timestamp != 5000+90000 {
		t.Fatalf("rewriter sai: seq=%d ts=%d", pk2.SequenceNumber, pk2.Timestamp)
	}
	s3 := StreamSettings{Codec: "av1", FPS: 120, Kbps: 50000, Mode: "graphics"}
	t.Log(strings.Join(buildVideoArgs(videoPlan(encs, s3, mon)[0], mon, s3, 5000), " "))
	if c := chooseCodec([]string{"av1", "h265", "h264"}, encs); c != "av1" {
		t.Fatal(c)
	}
	if c := chooseCodec([]string{"vp9", "h264"}, encs); c != "h264" {
		t.Fatal(c)
	}
	w, h, _ := targetSize(platform.Monitor{W: 3840, H: 2160}, StreamSettings{MaxW: 2400, MaxH: 1080})
	t.Log("fit 4K->phone:", w, h)

}
