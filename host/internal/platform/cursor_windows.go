//go:build windows

package platform

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"sync"
	"unsafe"
)

type cursorInfo struct {
	CbSize  uint32
	Flags   uint32
	HCursor uintptr
	Pt      point
}

type iconInfo struct {
	FIcon    int32
	XHotspot uint32
	YHotspot uint32
	_        uint32
	HbmMask  uintptr
	HbmColor uintptr
}

type bitmap struct {
	Type       int32
	Width      int32
	Height     int32
	WidthBytes int32
	Planes     uint16
	BitsPixel  uint16
	_          uint32
	Bits       uintptr
}

type bitmapInfoHeader struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
	Colors        [2]uint32
}

var (
	stdOnce    sync.Once
	stdCursors map[uintptr]string
	shapeCache sync.Map // handle -> CursorShape
)

func loadStdCursors() {
	ids := map[uintptr]string{
		32512: "default", 32513: "text", 32514: "wait", 32515: "crosshair", 32516: "default",
		32642: "nwse-resize", 32643: "nesw-resize", 32644: "ew-resize", 32645: "ns-resize",
		32646: "move", 32648: "not-allowed", 32649: "pointer", 32650: "progress", 32651: "help",
	}
	stdCursors = map[uintptr]string{}
	for id, css := range ids {
		h, _, _ := procLoadCursorW.Call(0, id)
		if h != 0 {
			stdCursors[h] = css
		}
	}
}

// GetCursor đọc vị trí và trạng thái hiển thị của con trỏ chuột.
func GetCursor() CursorState {
	ci := cursorInfo{CbSize: uint32(unsafe.Sizeof(cursorInfo{}))}
	r, _, _ := procGetCursorInfo.Call(uintptr(unsafe.Pointer(&ci)))
	if r == 0 {
		var p point
		procGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
		return CursorState{X: int(p.X), Y: int(p.Y), Visible: true}
	}
	return CursorState{X: int(ci.Pt.X), Y: int(ci.Pt.Y), Visible: ci.Flags&1 != 0 && ci.HCursor != 0, Handle: ci.HCursor}
}

// GetCursorShape trả về hình dạng con trỏ (có cache theo handle).
func GetCursorShape(h uintptr) CursorShape {
	stdOnce.Do(loadStdCursors)
	if css, ok := stdCursors[h]; ok {
		return CursorShape{CSS: css}
	}
	if v, ok := shapeCache.Load(h); ok {
		return v.(CursorShape)
	}
	s := extractCursor(h)
	shapeCache.Store(h, s)
	return s
}

func extractCursor(h uintptr) CursorShape {
	var ii iconInfo
	if r, _, _ := procGetIconInfo.Call(h, uintptr(unsafe.Pointer(&ii))); r == 0 {
		return CursorShape{CSS: "default"}
	}
	defer func() {
		if ii.HbmMask != 0 {
			procDeleteObject.Call(ii.HbmMask)
		}
		if ii.HbmColor != 0 {
			procDeleteObject.Call(ii.HbmColor)
		}
	}()
	hdc, _, _ := procGetDC.Call(0)
	defer procReleaseDC.Call(0, hdc)

	read := func(hbm uintptr) (w, hgt int, px []byte) {
		var bm bitmap
		procGetObjectW.Call(hbm, unsafe.Sizeof(bm), uintptr(unsafe.Pointer(&bm)))
		w, hgt = int(bm.Width), int(bm.Height)
		if w <= 0 || hgt <= 0 || w > 256 || hgt > 512 {
			return 0, 0, nil
		}
		bi := bitmapInfoHeader{Size: 40, Width: int32(w), Height: -int32(hgt), Planes: 1, BitCount: 32}
		px = make([]byte, w*hgt*4)
		procGetDIBits.Call(hdc, hbm, 0, uintptr(hgt), uintptr(unsafe.Pointer(&px[0])), uintptr(unsafe.Pointer(&bi)), 0)
		return
	}

	var img *image.NRGBA
	if ii.HbmColor != 0 {
		w, hgt, col := read(ii.HbmColor)
		if col == nil {
			return CursorShape{CSS: "default"}
		}
		_, _, mask := read(ii.HbmMask)
		img = image.NewNRGBA(image.Rect(0, 0, w, hgt))
		hasAlpha := false
		for i := 3; i < len(col); i += 4 {
			if col[i] != 0 {
				hasAlpha = true
				break
			}
		}
		for i := 0; i < w*hgt; i++ {
			b, g, r, a := col[i*4], col[i*4+1], col[i*4+2], col[i*4+3]
			if !hasAlpha {
				a = 255
				if mask != nil && len(mask) >= (i+1)*4 && mask[i*4] != 0 {
					a = 0
				}
			}
			img.Pix[i*4], img.Pix[i*4+1], img.Pix[i*4+2], img.Pix[i*4+3] = r, g, b, a
		}
	} else {
		// Con trỏ đơn sắc: nửa trên là AND mask, nửa dưới là XOR mask.
		w, h2, m := read(ii.HbmMask)
		if m == nil || h2 < 2 {
			return CursorShape{CSS: "default"}
		}
		hgt := h2 / 2
		img = image.NewNRGBA(image.Rect(0, 0, w, hgt))
		for y := 0; y < hgt; y++ {
			for x := 0; x < w; x++ {
				and := m[(y*w+x)*4] != 0
				xor := m[((y+hgt)*w+x)*4] != 0
				var c color.NRGBA
				switch {
				case !and && !xor:
					c = color.NRGBA{0, 0, 0, 255}
				case !and && xor:
					c = color.NRGBA{255, 255, 255, 255}
				case and && xor: // đảo màu nền → vẽ đen viền rõ
					c = color.NRGBA{0, 0, 0, 200}
				}
				img.SetNRGBA(x, y, c)
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return CursorShape{CSS: "default"}
	}
	b := img.Bounds()
	return CursorShape{
		PNG:  "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()),
		HotX: int(ii.XHotspot), HotY: int(ii.YHotspot), W: b.Dx(), H: b.Dy(),
	}
}
