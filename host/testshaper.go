package main

import (
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/pion/rtp"
)

// testShaper (chỉ dùng khi chạy thử, build -tags tdtest): giả lập một đường truyền hẹp cho luồng video – giới hạn tốc độ,
// gói vượt quá thì xếp hàng (tối đa ~300 ms) rồi bị bỏ, giống hàng đợi của bộ định tuyến/máy chủ trung chuyển.
// Tốc độ đọc từ file link.txt trong TAILDESK_TEST_DIR (kbps; 0 hoặc không có file = không giới hạn) nên đổi được giữa chừng.
type testShaper struct {
	out    func(*rtp.Packet)
	mu     sync.Mutex
	q      []*rtp.Packet
	at     []time.Time // lúc từng gói vào hàng đợi
	qBytes int
}

func newTestShaper(out func(*rtp.Packet)) *testShaper {
	dir := os.Getenv("TAILDESK_TEST_DIR")
	if dir == "" {
		return nil
	}
	t := &testShaper{out: out}
	go func() {
		tokens, last, rate := 0.0, time.Now(), 0
		tick := 0
		var delaySum time.Duration
		var nSent, nDrop, bytes int
		for {
			time.Sleep(2 * time.Millisecond)
			if tick%250 == 0 {
				b, _ := os.ReadFile(dir + "/link.txt")
				rate, _ = strconv.Atoi(string(trimSpace(b)))
				if f, err := os.OpenFile(dir+"/linkstats.txt", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
					d := 0.0
					if nSent > 0 {
						d = float64(delaySum.Milliseconds()) / float64(nSent)
					}
					// giới hạn kbps | trễ hàng đợi trung bình ms | số gói gửi | số gói bỏ | kbps thực gửi (mỗi ~0,5 giây)
					f.WriteString(strconv.Itoa(rate) + " " + strconv.FormatFloat(d, 'f', 1, 64) + " " + strconv.Itoa(nSent) + " " + strconv.Itoa(nDrop) + " " + strconv.Itoa(bytes*8/500) + "\n")
					f.Close()
				}
				delaySum, nSent, nDrop, bytes = 0, 0, 0, 0
			}
			tick++
			now := time.Now()
			el := now.Sub(last).Seconds()
			last = now
			t.mu.Lock()
			if rate <= 0 {
				q := t.q
				t.q, t.at, t.qBytes = nil, nil, 0
				t.mu.Unlock()
				for _, p := range q {
					t.out(p)
					nSent++
					bytes += len(p.Payload) + 12
				}
				continue
			}
			bps := float64(rate) * 125 // byte/giây
			tokens = min(tokens+bps*el, bps*0.02)
			var send []*rtp.Packet
			for len(t.q) > 0 && float64(len(t.q[0].Payload)+12) <= tokens {
				p := t.q[0]
				delaySum += now.Sub(t.at[0])
				nSent++
				bytes += len(p.Payload) + 12
				t.q, t.at = t.q[1:], t.at[1:]
				tokens -= float64(len(p.Payload) + 12)
				t.qBytes -= len(p.Payload) + 12
				send = append(send, p)
			}
			for float64(t.qBytes) > bps*0.3 && len(t.q) > 0 { // hàng đợi quá 300 ms → bỏ gói cũ nhất
				t.qBytes -= len(t.q[0].Payload) + 12
				t.q, t.at = t.q[1:], t.at[1:]
				nDrop++
			}
			t.mu.Unlock()
			for _, p := range send {
				t.out(p)
			}
		}
	}()
	return t
}

func trimSpace(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r' || b[len(b)-1] == ' ') {
		b = b[:len(b)-1]
	}
	return b
}

func (t *testShaper) push(p *rtp.Packet) {
	c := p.Clone()
	t.mu.Lock()
	t.q = append(t.q, c)
	t.at = append(t.at, time.Now())
	t.qBytes += len(c.Payload) + 12
	t.mu.Unlock()
}
