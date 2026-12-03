package main

import (
	"fmt"
	"time"
)

// Tự chỉnh bitrate theo mạng (ABR).
//
// Trước bản 1.4.0 máy host luôn gửi đúng bitrate người dùng đặt. Qua Internet (nhất là khi Tailscale phải đi vòng qua máy chủ
// trung chuyển) đường truyền thường chỉ chịu được vài Mbps: gửi nhiều hơn thì gói dồn lại trong hàng đợi → trễ hàng giây,
// mất gói, hình đứng. Giờ thiết bị báo về mỗi giây (tỉ lệ mất gói, độ trễ vòng, tốc độ thực nhận) và máy host tự hạ bitrate
// khi nghẽn, rồi dò tăng dần trở lại khi đường truyền thông thoáng. Bitrate người dùng đặt trở thành MỨC TỐI ĐA.

type abrSample struct {
	Loss float64 `json:"loss"` // % gói mất trong giây vừa rồi
	RTT  float64 `json:"rtt"`  // ms
	Recv float64 `json:"kbps"` // tốc độ video thiết bị thực nhận (kbps)
	FPS  float64 `json:"fps"`
}

type abrState struct {
	on         bool
	ceil       int // mức tối đa (người dùng đặt)
	floor      int
	target     int
	bad, good  int
	minRTT     float64
	rtts       []float64
	lastChange time.Time
	sent       []float64 // tốc độ gửi mấy giây gần nhất
	recv       []float64

	// Sức chứa đường truyền đo được lúc nghẽn (kbps; 0 = chưa biết). Dưới mức này thì tăng nhanh và an toàn; muốn vượt
	// qua nó phải "dò thử" – việc có thể làm hình khựng nếu mạng chưa khá hơn – nên chỉ làm thưa dần.
	capEst    float64
	capAt     time.Time     // lần nghẽn / dò thử thất bại gần nhất
	probeWait time.Duration // chờ bao lâu sau capAt mới dò thử vượt sức chứa
	probeAt   time.Time     // đang dò thử từ lúc nào (zero = không)
	prevGood  int           // mức trước lần tăng gần nhất
}

const (
	abrProbeBase = 45 * time.Second
	abrProbeMax  = 5 * time.Minute
)

func newABR(ceil int, path string) abrState {
	a := abrState{on: true, ceil: ceil, floor: 700, probeWait: abrProbeBase}
	if a.floor > ceil {
		a.floor = ceil
	}
	// Mức khởi đầu theo loại đường truyền; từ đó tăng nhanh tới mức tối đa nếu mạng chịu được.
	start := ceil
	switch path {
	case "lan":
	case "ts-direct":
		start = 12000
	case "ts-peer": // trạm trung chuyển riêng: nhanh hơn DERP nhưng còn tuỳ đường lên mạng của trạm
		start = 8000
	case "direct":
		start = 8000
	default: // Tailscale qua máy chủ trung chuyển, hoặc chưa rõ
		start = 4000
	}
	a.target = min(ceil, start)
	return a
}

func avg(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	t := 0.0
	for _, x := range v {
		t += x
	}
	return t / float64(len(v))
}

func push(v []float64, x float64, n int) []float64 {
	v = append(v, x)
	if len(v) > n {
		v = v[len(v)-n:]
	}
	return v
}

// pathImproved: đường truyền vừa tốt lên hẳn (Tailscale chuyển từ đi vòng sang nối thẳng) → bỏ giới hạn đã đo, tăng nhanh lại.
func (a *abrState) pathImproved() {
	a.capEst, a.probeAt, a.probeWait, a.good = 0, time.Time{}, abrProbeBase, 0
}

// observe nhận số đo của một giây. Trả về bitrate mới (kbps) và lý do nếu cần đổi, ngược lại 0.
func (a *abrState) observe(now time.Time, sm abrSample, sentKbps float64) (int, string) {
	if !a.on || a.target <= 0 {
		return 0, ""
	}
	// Vài giây đầu sau khi đổi: encoder đang chuyển, số đo chưa phản ánh mức mới.
	settle := 2500 * time.Millisecond
	if !a.probeAt.IsZero() {
		settle = 1500 * time.Millisecond // đang dò thử: theo dõi sớm hơn để kịp quay về
	}
	if now.Sub(a.lastChange) < settle {
		a.sent, a.recv = nil, nil
		return 0, ""
	}
	a.sent, a.recv = push(a.sent, sentKbps, 3), push(a.recv, sm.Recv, 3)
	if sm.RTT > 0 {
		a.rtts = push(a.rtts, sm.RTT, 60)
		a.minRTT = a.rtts[0]
		for _, r := range a.rtts {
			a.minRTT = min(a.minRTT, r)
		}
	}
	lossBad := sm.Loss >= 4
	rttBad := a.minRTT > 0 && sm.RTT > max(a.minRTT*1.8, a.minRTT+60)
	// Thiết bị nhận được ít hơn hẳn lượng đã gửi: gói đang dồn lại hoặc bị bỏ ở đâu đó trên đường.
	thruBad := len(a.sent) >= 2 && avg(a.sent) > 400 && avg(a.recv) < 0.72*avg(a.sent)
	if lossBad || rttBad || thruBad {
		a.bad++
		a.good = 0
	} else {
		a.bad = 0
		a.good++
	}
	probing := !a.probeAt.IsZero()
	if probing && a.good >= 10 { // dò thử đứng vững 10 giây: mạng đã khá hơn → bỏ giới hạn cũ, tăng nhanh trở lại
		a.probeAt, a.capEst, a.probeWait = time.Time{}, 0, abrProbeBase
		probing = false
	}
	// Đang dò thử thì một giây xấu là đủ để quay về (khỏi kéo dài lúc hình khựng); bình thường cần hai giây liền.
	if (a.bad >= 2 || (probing && a.bad >= 1)) && a.target > a.floor {
		nt := float64(a.target) * 0.7
		why := fmt.Sprintf("mất gói %.1f%%", sm.Loss)
		if rttBad && !lossBad {
			why = fmt.Sprintf("độ trễ vòng tăng lên %.0f ms (bình thường %.0f ms)", sm.RTT, a.minRTT)
		}
		if thruBad && sm.Recv > 0 {
			// Lượng thiết bị thực nhận trong giây vừa rồi chính là sức chứa hiện tại của đường truyền: xuống ngay dưới mức đó.
			nt = min(nt, sm.Recv*0.9)
			a.capEst = sm.Recv
			why = fmt.Sprintf("thiết bị chỉ nhận được %.1f/%.1f Mbps", sm.Recv/1000, avg(a.sent)/1000)
		} else if a.capEst == 0 || float64(a.target) < a.capEst {
			a.capEst = float64(a.target) // nghẽn ngay ở mức đang chạy
		}
		if probing && a.prevGood > 0 {
			nt = float64(a.prevGood) // dò thử thất bại: về đúng mức đang chạy tốt, lần sau chờ lâu hơn mới dò lại
			a.probeWait = min(a.probeWait*2, abrProbeMax)
			why = "dò thử mức cao hơn chưa được, " + why
		}
		a.probeAt, a.capAt = time.Time{}, now
		a.bad, a.good = 0, 0
		n := max(a.floor, int(nt))
		if n < a.target {
			a.target, a.lastChange = n, now
			return n, "mạng nghẽn (" + why + ")"
		}
		return 0, ""
	}
	if probing || a.good < 4 || a.target >= a.ceil {
		return 0, ""
	}
	// Chỉ tăng khi đang thật sự dùng gần hết mức hiện tại (hình tĩnh thì chưa biết mạng chịu được hơn hay không).
	if avg(a.sent) < 0.5*float64(a.target) {
		return 0, ""
	}
	n, why := 0, "mạng thông thoáng"
	safe := int(a.capEst * 0.92)
	switch {
	case a.capEst == 0: // chưa từng nghẽn (hoặc giới hạn cũ đã bỏ): tăng nhanh
		n = int(float64(a.target)*1.5) + 1
	case a.target < safe*97/100: // còn dưới sức chứa đã đo: lên thẳng sát mức đó
		n = min(safe, int(float64(a.target)*1.5)+1)
	case now.Sub(a.capAt) >= a.probeWait: // đã ổn định đủ lâu ở sát sức chứa: dò thử cao hơn một bậc
		n = int(float64(a.target)*1.15) + 1
		a.probeAt = now
		why = "dò thử mức cao hơn"
	default:
		return 0, ""
	}
	n = min(a.ceil, n)
	if n <= a.target {
		return 0, ""
	}
	a.prevGood = a.target
	a.target, a.lastChange, a.good = n, now, 0
	return n, why
}
