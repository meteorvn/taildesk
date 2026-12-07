package platform

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func TestPNGDIBRoundTrip(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 5, 3)) // rộng 5 → mỗi dòng 24 bit phải đệm thêm 1 byte
	for y := 0; y < 3; y++ {
		for x := 0; x < 5; x++ {
			src.SetNRGBA(x, y, color.NRGBA{uint8(x * 50), uint8(y * 100), uint8(x*10 + y), 255})
		}
	}
	src.SetNRGBA(4, 2, color.NRGBA{0, 0, 0, 0}) // trong suốt → nền trắng
	var buf bytes.Buffer
	png.Encode(&buf, src)
	dib, err := PNGToDIB(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if len(dib) != 40+16*3 || binary.LittleEndian.Uint16(dib[14:]) != 24 {
		t.Fatalf("kích thước DIB sai: %d", len(dib))
	}
	back, err := DIBToPNG(dib)
	if err != nil {
		t.Fatal(err)
	}
	img, _ := png.Decode(bytes.NewReader(back))
	for y := 0; y < 3; y++ {
		for x := 0; x < 5; x++ {
			want := src.NRGBAAt(x, y)
			if x == 4 && y == 2 {
				want = color.NRGBA{255, 255, 255, 255}
			}
			if got := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA); got != want {
				t.Fatalf("điểm (%d,%d): %v, cần %v", x, y, got, want)
			}
		}
	}
}

// Ảnh chụp màn hình của Windows: DIB 32 bit, BI_BITFIELDS, alpha toàn 0, dòng trên cùng trước (chiều cao âm).
func TestDIB32Bitfields(t *testing.T) {
	d := make([]byte, 40+12+2*2*4)
	binary.LittleEndian.PutUint32(d[0:], 40)
	binary.LittleEndian.PutUint32(d[4:], 2)
	binary.LittleEndian.PutUint32(d[8:], uint32(0xFFFFFFFE)) // -2
	binary.LittleEndian.PutUint16(d[12:], 1)
	binary.LittleEndian.PutUint16(d[14:], 32)
	binary.LittleEndian.PutUint32(d[16:], 3)
	binary.LittleEndian.PutUint32(d[40:], 0x00FF0000)
	binary.LittleEndian.PutUint32(d[44:], 0x0000FF00)
	binary.LittleEndian.PutUint32(d[48:], 0x000000FF)
	px := []uint32{0x00FF0000, 0x0000FF00, 0x000000FF, 0x00102030}
	for i, v := range px {
		binary.LittleEndian.PutUint32(d[52+i*4:], v)
	}
	out, err := DIBToPNG(d)
	if err != nil {
		t.Fatal(err)
	}
	img, _ := png.Decode(bytes.NewReader(out))
	want := []color.NRGBA{{255, 0, 0, 255}, {0, 255, 0, 255}, {0, 0, 255, 255}, {0x10, 0x20, 0x30, 255}}
	for i, w := range want {
		if got := color.NRGBAModel.Convert(img.At(i%2, i/2)).(color.NRGBA); got != w {
			t.Fatalf("điểm %d: %v, cần %v", i, got, w)
		}
	}
	if _, err := DIBToPNG(d[:50]); err == nil {
		t.Fatal("DIB cụt phải báo lỗi")
	}
}
