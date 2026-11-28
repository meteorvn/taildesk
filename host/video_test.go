// Kiểm thử cách dựng lệnh FFmpeg và chọn codec.
package main

import (
	"strings"
	"taildesk/host/internal/platform"
	"testing"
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
	t.Log(strings.Join(buildVideoArgs(videoAttempt{encs[1], true, false}, imon, s2, 5000), " "))
	amf := Encoder{"hevc_amf", "h265", "amd"}
	cross := strings.Join(buildVideoArgs(videoAttempt{amf, false, false}, mon, s, 5000), " ")
	t.Log("NVIDIA màn hình + AMD mã hoá:", cross)
	if !strings.Contains(cross, "d3d11va=d3d_b:1") {
		t.Fatal("thiếu thiết bị d3d11 thứ hai")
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
