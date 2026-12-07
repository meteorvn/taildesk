package platform

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	_ "image/jpeg"
	"image/png"
)

// Chuyển đổi giữa PNG và DIB (dạng hình bitmap mà clipboard của Windows dùng – CF_DIB). Viết thuần Go để kiểm thử được
// trên mọi hệ điều hành.

const maxClipPixels = 64 << 20 // 64 triệu điểm ảnh (vd 8K × 8K), tránh hình hỏng làm tốn hết bộ nhớ

// PNGToDIB giải mã PNG (hoặc JPEG) thành DIB 24 bit. Phần trong suốt được đặt lên nền trắng: DIB 24 bit dán được vào mọi
// ứng dụng (Paint, Word, Zalo…), còn ứng dụng hiểu độ trong suốt sẽ lấy bản PNG đặt kèm trong clipboard.
func PNGToDIB(data []byte) ([]byte, error) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 || w > 32768 || h > 32768 || w*h > maxClipPixels {
		return nil, errors.New("hình quá lớn")
	}
	stride := (w*3 + 3) &^ 3
	out := make([]byte, 40+stride*h)
	binary.LittleEndian.PutUint32(out[0:], 40)
	binary.LittleEndian.PutUint32(out[4:], uint32(w))
	binary.LittleEndian.PutUint32(out[8:], uint32(h)) // dương = dòng dưới cùng trước
	binary.LittleEndian.PutUint16(out[12:], 1)
	binary.LittleEndian.PutUint16(out[14:], 24)
	binary.LittleEndian.PutUint32(out[20:], uint32(stride*h))
	binary.LittleEndian.PutUint32(out[24:], 3780) // 96 dpi
	binary.LittleEndian.PutUint32(out[28:], 3780)
	nrgba, fast := img.(*image.NRGBA)
	for y := 0; y < h; y++ {
		row := out[40+(h-1-y)*stride:]
		for x := 0; x < w; x++ {
			var r, g, bl, a uint32
			if fast {
				p := nrgba.Pix[nrgba.PixOffset(b.Min.X+x, b.Min.Y+y):]
				r, g, bl, a = uint32(p[0]), uint32(p[1]), uint32(p[2]), uint32(p[3])
			} else {
				c := color.NRGBAModel.Convert(img.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
				r, g, bl, a = uint32(c.R), uint32(c.G), uint32(c.B), uint32(c.A)
			}
			if a != 255 { // đặt lên nền trắng
				r = (r*a + 255*(255-a)) / 255
				g = (g*a + 255*(255-a)) / 255
				bl = (bl*a + 255*(255-a)) / 255
			}
			row[x*3], row[x*3+1], row[x*3+2] = byte(bl), byte(g), byte(r)
		}
	}
	return out, nil
}

// DIBToPNG chuyển DIB (24 hoặc 32 bit, không nén) trong clipboard thành PNG.
func DIBToPNG(d []byte) ([]byte, error) {
	if len(d) < 40 {
		return nil, errors.New("DIB quá ngắn")
	}
	hdr := int(binary.LittleEndian.Uint32(d[0:]))
	w := int(int32(binary.LittleEndian.Uint32(d[4:])))
	h := int(int32(binary.LittleEndian.Uint32(d[8:])))
	bpp := int(binary.LittleEndian.Uint16(d[14:]))
	comp := binary.LittleEndian.Uint32(d[16:])
	clrUsed := int(binary.LittleEndian.Uint32(d[32:]))
	topDown := h < 0
	if topDown {
		h = -h
	}
	if hdr < 40 || hdr > len(d) || w <= 0 || h <= 0 || w > 32768 || h > 32768 || w*h > maxClipPixels {
		return nil, errors.New("DIB không hợp lệ")
	}
	if (bpp != 24 && bpp != 32) || (comp != 0 && comp != 3 && comp != 6) {
		return nil, errors.New("dạng DIB chưa hỗ trợ")
	}
	rm, gm, bm, am := uint32(0x00FF0000), uint32(0x0000FF00), uint32(0x000000FF), uint32(0xFF000000)
	off := hdr
	if comp == 3 || comp == 6 {
		mo := 40 // với header 40 byte, các mặt nạ màu nằm ngay sau header; header V4/V5 chứa sẵn ở vị trí 40
		if len(d) < mo+12 {
			return nil, errors.New("DIB thiếu mặt nạ màu")
		}
		rm, gm, bm = binary.LittleEndian.Uint32(d[mo:]), binary.LittleEndian.Uint32(d[mo+4:]), binary.LittleEndian.Uint32(d[mo+8:])
		am = 0
		if hdr >= 56 || comp == 6 {
			if len(d) >= mo+16 {
				am = binary.LittleEndian.Uint32(d[mo+12:])
			}
		}
		if hdr == 40 {
			off += 12
			if comp == 6 {
				off += 4
			}
		}
	}
	off += clrUsed * 4
	stride := (w*bpp/8 + 3) &^ 3
	if off+stride*h > len(d) {
		// Một số chương trình ghi thêm 12 byte mặt nạ sau header V5; thử lùi lại nếu thiếu đúng chừng đó.
		if off-12 >= hdr && off-12+stride*h <= len(d) {
			off -= 12
		} else {
			return nil, errors.New("DIB thiếu dữ liệu")
		}
	}
	shift := func(m uint32) (s uint) {
		if m == 0 {
			return 0
		}
		for m&1 == 0 {
			m >>= 1
			s++
		}
		return
	}
	rs, gs, bs, as := shift(rm), shift(gm), shift(bm), shift(am)
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	anyAlpha := false
	for y := 0; y < h; y++ {
		sy := h - 1 - y
		if topDown {
			sy = y
		}
		src := d[off+sy*stride:]
		dst := img.Pix[y*img.Stride:]
		for x := 0; x < w; x++ {
			if bpp == 24 {
				dst[x*4], dst[x*4+1], dst[x*4+2], dst[x*4+3] = src[x*3+2], src[x*3+1], src[x*3], 255
				continue
			}
			v := binary.LittleEndian.Uint32(src[x*4:])
			a := byte(0)
			if am != 0 {
				a = byte((v & am) >> as)
			}
			if a != 0 {
				anyAlpha = true
			}
			dst[x*4], dst[x*4+1], dst[x*4+2], dst[x*4+3] = byte((v&rm)>>rs), byte((v&gm)>>gs), byte((v&bm)>>bs), a
		}
	}
	if bpp == 32 {
		// Kênh alpha trong CF_DIB thường bị bỏ trống (toàn 0) → coi là hình đặc. Có alpha thật thì Windows lưu màu đã nhân
		// sẵn với alpha → chia lại.
		for i := 0; i < len(img.Pix); i += 4 {
			a := uint32(img.Pix[i+3])
			switch {
			case !anyAlpha:
				img.Pix[i+3] = 255
			case a != 0 && a != 255:
				for k := 0; k < 3; k++ {
					if v := uint32(img.Pix[i+k]) * 255 / a; v > 255 {
						img.Pix[i+k] = 255
					} else {
						img.Pix[i+k] = byte(v)
					}
				}
			}
		}
	}
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
