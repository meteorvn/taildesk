package main

import (
	"os/exec"
	"strings"
	"testing"

	"taildesk/host/internal/platform"
)

// Chạy thử FFmpeg thật với đúng bộ tham số AV1 kiểu Chrome Remote Desktop (4:2:0, 4:4:4 và bộ tham số an toàn):
// libaom phải nhận hết các tuỳ chọn. Bỏ qua nếu máy không có FFmpeg kèm libaom.
func TestAomArgsAccepted(t *testing.T) {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("không có ffmpeg")
	}
	if out, _ := exec.Command(ff, "-hide_banner", "-encoders").Output(); !strings.Contains(string(out), "libaom-av1") {
		t.Skip("ffmpeg không có libaom")
	}
	e := Encoder{"libaom-av1", "av1", "cpu"}
	for _, tc := range []struct {
		name string
		s    StreamSettings
		safe bool
		thr  int
	}{
		{"420", StreamSettings{Kbps: 3000, FPS: 60, Mode: "balanced"}, false, 2},
		{"444-do-hoa", StreamSettings{Kbps: 8000, FPS: 60, Mode: "graphics", c444: true}, false, 8},
		{"16-luong", StreamSettings{Kbps: 8000, FPS: 60, Mode: "gaming"}, false, 16},
		{"an-toan", StreamSettings{Kbps: 3000, FPS: 60}, true, 2},
	} {
		enc := aomArgs(tc.s, tc.thr)
		if tc.safe {
			enc = safeEncoderArgs(e, tc.s)
		}
		args := append([]string{"-hide_banner", "-nostdin", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=1280x720:rate=30",
			"-frames:v", "8", "-vf", "format=" + crdPix(e, tc.s), "-c:v", e.Name}, enc...)
		args = append(args, "-f", "null", "-")
		if out, err := exec.Command(ff, args...).CombinedOutput(); err != nil {
			t.Errorf("%s: FFmpeg từ chối tham số: %v\n%s", tc.name, err, out)
		}
	}
}

func TestEncoderPlanSoft(t *testing.T) {
	encs := []Encoder{{"av1_nvenc", "av1", "nvidia"}, {"libaom-av1", "av1", "cpu"}, {"libx264", "h264", "cpu"}}
	mon := platform.Monitor{Vendor: "nvidia"}
	if p := encoderPlan(encs, "av1", mon, false); len(p) != 2 || p[0].Name != "av1_nvenc" || crdStyle(p[0]) {
		t.Fatalf("mặc định phải ưu tiên phần cứng: %v", p)
	}
	if p := encoderPlan(encs, "av1", mon, true); len(p) != 1 || p[0].Name != "libaom-av1" || !crdStyle(p[0]) {
		t.Fatalf("chọn mã hoá CPU phải chỉ còn libaom: %v", p)
	}
	if crdStyle(Encoder{"libx264", "h264", "cpu"}) {
		t.Fatal("libx264 không phải kiểu CRD")
	}
	if encoderSig("8.0") == "8.0" || !strings.Contains(encoderSig("8.0"), "libaom-av1") {
		t.Fatal("dấu dò encoder phải gồm danh sách encoder")
	}
}
