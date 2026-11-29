//go:build windows

package platform

import (
	"context"
	"fmt"
	"io"
	"runtime"
	"time"
	"unsafe"
)

var (
	clsidMMDeviceEnumerator = guid{0xBCDE0395, 0xE52F, 0x467C, [8]byte{0x8E, 0x3D, 0xC4, 0x57, 0x92, 0x91, 0x69, 0x2E}}
	iidIMMDeviceEnumerator  = guid{0xA95664D2, 0x9614, 0x4F35, [8]byte{0xA7, 0x46, 0xDE, 0x8D, 0xB6, 0x36, 0x17, 0xE6}}
	iidIAudioClient         = guid{0x1CB9AD4C, 0xDBFA, 0x4C32, [8]byte{0xB1, 0x78, 0xC2, 0xF5, 0x68, 0xA7, 0x03, 0xB2}}
	iidIAudioCaptureClient  = guid{0xC8ADBD64, 0xE71E, 0x48A0, [8]byte{0xA4, 0xDE, 0x18, 0x5C, 0x39, 0x5C, 0xD3, 0x17}}
)

type waveFormatEx struct {
	FormatTag      uint16
	Channels       uint16
	SamplesPerSec  uint32
	AvgBytesPerSec uint32
	BlockAlign     uint16
	BitsPerSample  uint16
	CbSize         uint16
}

// AudioFormat mô tả định dạng PCM mà CaptureLoopback ghi ra.
type AudioFormat struct {
	SampleRate int
	Channels   int
	Float      bool // true: f32le, false: s16le
	Bits       int
}

// FFmpegFormat trả về tên định dạng PCM cho tham số -f của FFmpeg.
func (f AudioFormat) FFmpegFormat() string {
	if f.Float {
		return "f32le"
	}
	switch f.Bits {
	case 32:
		return "s32le"
	case 24:
		return "s24le"
	}
	return "s16le"
}

// CaptureLoopback thu âm thanh đang phát trên loa mặc định (WASAPI loopback) và ghi PCM vào w.
// ready được gọi một lần với định dạng âm thanh trước khi bắt đầu ghi.
func CaptureLoopback(ctx context.Context, ready func(AudioFormat) (io.Writer, error)) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	procCoInitializeEx.Call(0, 0) // COINIT_MULTITHREADED

	var enum uintptr
	hr, _, _ := procCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidMMDeviceEnumerator)), 0, 0x17 /*CLSCTX_ALL*/, uintptr(unsafe.Pointer(&iidIMMDeviceEnumerator)), uintptr(unsafe.Pointer(&enum)))
	if int32(hr) < 0 {
		return fmt.Errorf("CoCreateInstance(MMDeviceEnumerator) 0x%x", uint32(hr))
	}
	defer comRelease(enum)

	var dev uintptr
	if hr := comCall(enum, 4, 0 /*eRender*/, 0 /*eConsole*/, uintptr(unsafe.Pointer(&dev))); int32(hr) < 0 {
		return fmt.Errorf("không có thiết bị phát âm thanh mặc định (0x%x)", uint32(hr))
	}
	defer comRelease(dev)

	var client uintptr
	if hr := comCall(dev, 3, uintptr(unsafe.Pointer(&iidIAudioClient)), 0x17, 0, uintptr(unsafe.Pointer(&client))); int32(hr) < 0 {
		return fmt.Errorf("IMMDevice.Activate 0x%x", uint32(hr))
	}
	defer comRelease(client)

	var pwfx uintptr
	if hr := comCall(client, 8, uintptr(unsafe.Pointer(&pwfx))); int32(hr) < 0 {
		return fmt.Errorf("GetMixFormat 0x%x", uint32(hr))
	}
	defer procCoTaskMemFree.Call(pwfx)
	wfx := (*waveFormatEx)(unsafe.Pointer(pwfx))
	format := AudioFormat{SampleRate: int(wfx.SamplesPerSec), Channels: int(wfx.Channels), Bits: int(wfx.BitsPerSample)}
	switch wfx.FormatTag {
	case 3: // WAVE_FORMAT_IEEE_FLOAT
		format.Float = true
	case 0xFFFE: // WAVE_FORMAT_EXTENSIBLE: SubFormat ở offset 24
		sub := (*guid)(unsafe.Pointer(pwfx + 24))
		format.Float = sub.Data1 == 3
	}

	const bufferDuration = 200000 // 20 ms (đơn vị 100ns)
	if hr := comCall(client, 3, 0 /*SHARED*/, 0x00020000 /*LOOPBACK*/, bufferDuration, 0, pwfx, 0); int32(hr) < 0 {
		return fmt.Errorf("IAudioClient.Initialize 0x%x", uint32(hr))
	}
	var capture uintptr
	if hr := comCall(client, 14, uintptr(unsafe.Pointer(&iidIAudioCaptureClient)), uintptr(unsafe.Pointer(&capture))); int32(hr) < 0 {
		return fmt.Errorf("GetService(IAudioCaptureClient) 0x%x", uint32(hr))
	}
	defer comRelease(capture)

	w, err := ready(format)
	if err != nil {
		return err
	}
	if hr := comCall(client, 10); int32(hr) < 0 {
		return fmt.Errorf("IAudioClient.Start 0x%x", uint32(hr))
	}
	defer comCall(client, 11)

	frameBytes := int(wfx.BlockAlign)
	start := time.Now()
	var written int64 // số frame đã ghi
	silence := make([]byte, frameBytes*format.SampleRate/100)
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
		got := false
		for {
			var n uint32
			if hr := comCall(capture, 5, uintptr(unsafe.Pointer(&n))); int32(hr) < 0 {
				return fmt.Errorf("GetNextPacketSize 0x%x", uint32(hr))
			}
			if n == 0 {
				break
			}
			var data uintptr
			var frames, flags uint32
			if hr := comCall(capture, 3, uintptr(unsafe.Pointer(&data)), uintptr(unsafe.Pointer(&frames)), uintptr(unsafe.Pointer(&flags)), 0, 0); int32(hr) < 0 {
				return fmt.Errorf("GetBuffer 0x%x", uint32(hr))
			}
			size := int(frames) * frameBytes
			var chunk []byte
			if flags&0x2 != 0 || data == 0 { // AUDCLNT_BUFFERFLAGS_SILENT
				chunk = make([]byte, size)
			} else {
				chunk = make([]byte, size)
				copy(chunk, unsafe.Slice((*byte)(unsafe.Pointer(data)), size))
			}
			comCall(capture, 4, uintptr(frames))
			if _, err := w.Write(chunk); err != nil {
				return err
			}
			written += int64(frames)
			got = true
		}
		// Khi không có âm thanh nào phát, Windows không trả dữ liệu: tự chèn khoảng lặng
		// để dòng âm thanh liên tục và không tích luỹ độ trễ.
		if !got {
			expected := int64(time.Since(start).Seconds() * float64(format.SampleRate))
			for expected-written > int64(format.SampleRate/50) {
				if _, err := w.Write(silence); err != nil {
					return err
				}
				written += int64(format.SampleRate / 100)
			}
		} else {
			// đồng bộ lại mốc thời gian theo dữ liệu thật
			start = time.Now().Add(-time.Duration(float64(written) / float64(format.SampleRate) * float64(time.Second)))
		}
	}
}
