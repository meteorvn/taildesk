package main

import (
	"testing"

	"taildesk/host/internal/platform"
)

func TestPickCaret(t *testing.T) {
	mon := platform.Monitor{X: 0, Y: 0, W: 1920, H: 1080}
	field := platform.FocusField{Editable: true, X: 400, Y: 500, W: 600, H: 40}
	cases := []struct {
		name   string
		real   platform.Caret
		field  platform.FocusField
		watch  bool
		wantX  int
		wantNo bool
		active bool
	}{
		{"caret đúng trong ô", platform.Caret{Active: true, X: 420, Y: 505, H: 20}, field, true, 420, false, true},
		{"caret góc cửa sổ (0,0) lệch ô → dùng ô", platform.Caret{Active: true, X: 0, Y: 0, H: 16}, field, true, 400, false, true},
		{"caret khung trống → dùng ô", platform.Caret{Active: true, NoRect: true}, field, true, 400, false, true},
		{"caret ngoài màn hình, không biết ô → noPos", platform.Caret{Active: true, X: 5000, Y: 20, H: 16}, platform.FocusField{}, false, 0, true, true},
		{"không caret, có ô nhỏ", platform.Caret{}, field, true, 400, false, true},
		{"không caret, ô lớn → noPos", platform.Caret{}, platform.FocusField{Editable: true, X: 0, Y: 100, W: 1900, H: 800}, true, 0, true, true},
		{"không gì cả", platform.Caret{}, platform.FocusField{}, true, 0, false, false},
		{"caret hợp lệ, không theo dõi ô", platform.Caret{Active: true, X: 100, Y: 100, H: 20}, platform.FocusField{}, false, 100, false, true},
	}
	for _, c := range cases {
		got, no := pickCaret(c.real, c.field, c.watch, mon)
		if got.Active != c.active || no != c.wantNo || (c.active && !no && got.X != c.wantX) {
			t.Errorf("%s: got %+v noPos=%v", c.name, got, no)
		}
	}
}
