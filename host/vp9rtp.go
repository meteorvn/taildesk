package main

import "github.com/pion/rtp"

// vp9Fixer sửa phần mô tả gói VP9 (RFC 9628) do FFmpeg tạo ra. FFmpeg không bật cờ P ("khung này dự đoán từ khung trước")
// nên trình duyệt coi MỌI khung là khung chính: mất một gói thì cứ giải mã tiếp các khung sau thành hình lỗi, không biết
// phải xin khung chính mới – mà kiểu Chrome Remote Desktop gần như không tự phát khung chính. Ở đây đọc loại khung từ phần
// đầu khung VP9 và đặt cờ P đúng cho mọi gói của khung đó.
type vp9Fixer struct {
	inter bool // khung đang gửi là khung phụ thuộc (không phải khung chính)
}

// vp9DescLen trả về độ dài phần mô tả gói VP9 (không tính SS), hoặc -1 nếu gói không hợp lệ/không hỗ trợ.
func vp9DescLen(b []byte) int {
	if len(b) < 1 {
		return -1
	}
	d := b[0]
	n := 1
	if d&0x80 != 0 { // I: có picture ID (7 hoặc 15 bit)
		if len(b) <= n {
			return -1
		}
		if b[n]&0x80 != 0 {
			n += 2
		} else {
			n++
		}
	}
	if d&0x20 != 0 { // L: chỉ số lớp
		n++
		if d&0x10 == 0 { // chế độ không linh hoạt: thêm TL0PICIDX
			n++
		}
	}
	if d&0x10 != 0 && d&0x40 != 0 { // F và P: danh sách khung tham chiếu
		for {
			if len(b) <= n {
				return -1
			}
			more := b[n]&0x01 != 0
			n++
			if !more {
				break
			}
		}
	}
	if d&0x02 != 0 { // V: cấu trúc phân lớp – FFmpeg không tạo; không xử lý
		return -1
	}
	if n > len(b) {
		return -1
	}
	return n
}

// vp9IsKey đọc phần đầu khung VP9 (uncompressed header) để biết đây có phải khung chính không.
func vp9IsKey(f []byte) (key, ok bool) {
	if len(f) < 1 || f[0]>>6 != 2 { // frame_marker phải là 2
		return false, false
	}
	b := f[0]
	profile := int(b>>5&1) | int(b>>4&1)<<1
	bit := 3 // vị trí bit tiếp theo (đếm từ bit 7 xuống)
	if profile == 3 {
		bit-- // bit dự phòng
	}
	showExisting := b>>uint(bit)&1 == 1
	bit--
	if showExisting {
		return false, true
	}
	if bit < 0 {
		if len(f) < 2 {
			return false, false
		}
		return f[1]>>7&1 == 0, true
	}
	return b>>uint(bit)&1 == 0, true
}

func (v *vp9Fixer) fix(p *rtp.Packet) {
	n := vp9DescLen(p.Payload)
	if n < 0 {
		return
	}
	d := p.Payload[0]
	if d&0x08 != 0 { // B: gói đầu của một khung → đọc loại khung
		if key, ok := vp9IsKey(p.Payload[n:]); ok {
			v.inter = !key
		}
	}
	if d&0x10 != 0 { // chế độ linh hoạt cần danh sách tham chiếu – không tự thêm, giữ nguyên
		return
	}
	if v.inter {
		p.Payload[0] = d | 0x40
	} else {
		p.Payload[0] = d &^ 0x40
	}
}
