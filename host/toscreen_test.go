package main

import (
	"testing"

	"taildesk/host/internal/platform"
)

func TestToScreen(t *testing.T) {
	s := &Session{mon: platform.Monitor{X: 100, Y: 50, W: 1000, H: 500}}
	if x, y := s.toScreen(0.5, 0.5); x != 100+500 || y != 50+250 { // vuông góc trong màn hình
		t.Errorf("giữa màn hình: %d,%d", x, y)
	}
	if x, y := s.toScreen(1, 1); x != 100+999 || y != 50+499 {
		t.Errorf("góc dưới phải: %d,%d", x, y)
	}
	// Kéo thả ra ngoài khung: được đi tiếp (giới hạn trong vùng desktop), không bị kẹt ở mép màn hình
	if x, _ := s.toScreen(1.2, 0.5); x <= 100+999 {
		t.Errorf("kéo ra ngoài khung vẫn kẹt ở mép: %d", x)
	}
	if x, y := s.toScreen(-9, -9); x < 0 || y < 0 {
		t.Errorf("không được âm: %d,%d", x, y)
	}
}
