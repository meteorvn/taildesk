package main

import "taildesk/host/internal/platform"

// pickCaret quyết định báo cho thiết bị chỗ đang gõ ở đâu.
// real: con trỏ nhập kiểu cũ (GetGUIThreadInfo); field: ô đang nhận bàn phím (UI Automation, có thể rỗng).
// Trả về (vị trí, noPos). noPos=true nghĩa là đang gõ nhưng không rõ ở dòng nào → thiết bị bám theo con trỏ chuột.
//
// Con trỏ kiểu cũ hay trả toạ độ sai ngay khi bắt đầu gõ (góc cửa sổ, ngoài màn hình, hoặc lệch hẳn ô nhập) nên
// chỉ tin khi nó nằm trong màn hình đang chia sẻ và trong ô nhập (nếu biết ô).
func pickCaret(real platform.Caret, field platform.FocusField, watch bool, mon platform.Monitor) (platform.Caret, bool) {
	fieldOK := watch && field.Editable
	fieldPos := func() (platform.Caret, bool) {
		c := platform.Caret{Active: true, X: field.X, Y: field.Y, H: field.H}
		// Ô lớn (cả trang soạn thảo) hoặc không rõ vị trí: không biết đang gõ ở dòng nào.
		return c, field.H <= 0 || field.H > 140 || !onMonitor(c.X, c.Y, mon)
	}
	if real.Active && !real.NoRect {
		valid := real.H <= 140 && onMonitor(real.X, real.Y, mon)
		if valid && fieldOK && field.W > 0 && field.H > 0 {
			const tol = 80
			if real.X < field.X-tol || real.X > field.X+field.W+tol || real.Y < field.Y-tol || real.Y > field.Y+field.H+tol {
				valid = false // lệch hẳn ô đang gõ
			}
		}
		if valid {
			return real, false
		}
	}
	if fieldOK {
		return fieldPos()
	}
	if real.Active {
		return platform.Caret{Active: true}, true
	}
	return platform.Caret{}, false
}

func onMonitor(x, y int, m platform.Monitor) bool {
	return x >= m.X && y >= m.Y && x < m.X+m.W && y < m.Y+m.H
}
