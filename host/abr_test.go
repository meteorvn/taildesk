package main

import (
	"testing"
	"time"
)

// Mô phỏng một đường truyền có sức chứa cap (kbps): gửi quá thì thiết bị chỉ nhận được cap, phần dư mất/dồn hàng đợi.
func simulate(a *abrState, cap func(sec int) float64, demand float64, secs int) (targets []int) {
	now := time.Unix(1000, 0)
	for i := 0; i < secs; i++ {
		now = now.Add(time.Second)
		sent := min(demand, float64(a.target))
		c := cap(i)
		sm := abrSample{RTT: 40, Recv: min(sent, c)}
		if sent > c {
			sm.Loss = (sent - c) / sent * 100
			sm.RTT = 340 // hàng đợi đầy
		}
		a.observe(now, sm, sent)
		targets = append(targets, a.target)
	}
	return
}

func TestABRFindsCapacity(t *testing.T) {
	a := newABR(30000, "ts-relay")
	if a.target != 4000 {
		t.Fatalf("khởi đầu qua máy chủ trung chuyển phải thận trọng: %d", a.target)
	}
	// Đường truyền chịu được 6 Mbps, nội dung cần nhiều hơn mức đó.
	tg := simulate(&a, func(int) float64 { return 6000 }, 1e9, 180)
	over, last := 0, tg[len(tg)-60:]
	for _, v := range last {
		if v > 6000 {
			over++
		}
		if v < 2500 {
			t.Fatalf("hạ quá sâu so với sức chứa 6 Mbps: %d", v)
		}
	}
	if over > 6 { // chỉ thỉnh thoảng dò thử lên trên
		t.Fatalf("vượt sức chứa quá thường xuyên: %d/60 giây, %v", over, last)
	}
	t.Logf("60 giây cuối với đường truyền 6 Mbps: %v", last)
}

func TestABRDropsFastAndRecovers(t *testing.T) {
	a := newABR(20000, "lan")
	if a.target != 20000 {
		t.Fatal("LAN phải bắt đầu ở mức tối đa")
	}
	// 20 giây đầu thông thoáng, sau đó đường truyền tụt còn 3 Mbps trong 60 giây, rồi thông thoáng lại.
	capf := func(s int) float64 {
		if s >= 20 && s < 80 {
			return 3000
		}
		return 1e9
	}
	tg := simulate(&a, capf, 1e9, 260)
	t.Logf("%v", tg[20:140])
	if tg[19] != 20000 {
		t.Fatalf("mạng tốt không được tự hạ: %d", tg[19])
	}
	hit := -1
	for i := 20; i < 80; i++ {
		if tg[i] <= 3000 {
			hit = i - 20
			break
		}
	}
	if hit < 0 || hit > 15 {
		t.Fatalf("hạ xuống dưới sức chứa quá chậm (%d giây): %v", hit, tg[20:45])
	}
	if tg[259] < 15000 {
		t.Fatalf("không tăng lại sau khi mạng thông thoáng: %v", tg[200:])
	}
	t.Logf("xuống dưới 3 Mbps sau %d giây; cuối cùng %d kbps", hit, tg[259])
}

func TestABRStaticScreenKeepsTarget(t *testing.T) {
	a := newABR(30000, "ts-direct")
	start := a.target
	// Màn hình tĩnh: chỉ gửi ~200 kbps → chưa biết mạng chịu được bao nhiêu, không tự tăng bừa.
	tg := simulate(&a, func(int) float64 { return 5000 }, 200, 120)
	if tg[119] != start {
		t.Fatalf("màn hình tĩnh mà bitrate đổi: %d → %d", start, tg[119])
	}
}

func TestEffectiveSettings(t *testing.T) {
	s := &Session{settings: StreamSettings{Kbps: 30000, FPS: 60, Mode: "gaming"}}
	s.abr = newABR(30000, "lan")
	if e := s.effective(); e.Kbps != 30000 || e.FPS != 60 || e.MaxH != 0 {
		t.Fatalf("mạng tốt phải giữ nguyên cài đặt: %+v", e)
	}
	s.abr.target = 2000
	if e := s.effective(); e.Kbps != 2000 || e.FPS != 30 || e.MaxH != 1080 || !e.Smooth {
		t.Fatalf("2 Mbps → 30 khung/giây, tối đa 1080p: %+v", e)
	}
	s.abr.target = 1000
	if e := s.effective(); e.MaxH != 720 {
		t.Fatalf("1 Mbps → tối đa 720p: %+v", e)
	}
	s.settings.MaxW, s.settings.MaxH = 1280, 720 // người dùng đã chọn nhỏ hơn thì giữ
	s.abr.target = 3000
	if e := s.effective(); e.MaxH != 720 || e.MaxW != 1280 {
		t.Fatalf("không được nới giới hạn người dùng đã chọn: %+v", e)
	}
}
