//go:build windows

package platform

import (
	"context"
	"fmt"
	"io"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	iidIAudioRenderClient   = guid{0xF294ACFC, 0x3146, 0x4483, [8]byte{0xA7, 0xBF, 0xAD, 0xDC, 0xA7, 0xC2, 0x60, 0xE2}}
	iidIAudioEndpointVolume = guid{0x5CDF2C82, 0x841E, 0x4546, [8]byte{0x97, 0x22, 0x0C, 0xF7, 0x40, 0x78, 0x22, 0x9A}}
	pkeyDeviceFriendlyName  = struct {
		fmtid guid
		pid   uint32
	}{guid{0xa45c254e, 0xdf1c, 0x4efd, [8]byte{0x80, 0x20, 0x67, 0xd1, 0x46, 0xa8, 0x50, 0xe0}}, 14}
	procPropVariantClear = ole32.NewProc("PropVariantClear")
)

func newEnumerator() (uintptr, error) {
	procCoInitializeEx.Call(0, 0)
	var enum uintptr
	hr, _, _ := procCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidMMDeviceEnumerator)), 0, 0x17, uintptr(unsafe.Pointer(&iidIMMDeviceEnumerator)), uintptr(unsafe.Pointer(&enum)))
	if int32(hr) < 0 {
		return 0, fmt.Errorf("MMDeviceEnumerator 0x%x", uint32(hr))
	}
	return enum, nil
}

func deviceName(dev uintptr) string {
	var store uintptr
	if int32(comCall(dev, 4, 0 /*STGM_READ*/, uintptr(unsafe.Pointer(&store)))) < 0 || store == 0 {
		return ""
	}
	defer comRelease(store)
	var pv [24]byte // PROPVARIANT
	if int32(comCall(store, 5, uintptr(unsafe.Pointer(&pkeyDeviceFriendlyName)), uintptr(unsafe.Pointer(&pv[0])))) < 0 {
		return ""
	}
	defer procPropVariantClear.Call(uintptr(unsafe.Pointer(&pv[0])))
	if *(*uint16)(unsafe.Pointer(&pv[0])) != 31 { // VT_LPWSTR
		return ""
	}
	p := *(*uintptr)(unsafe.Pointer(&pv[8]))
	if p == 0 {
		return ""
	}
	var u []uint16
	for i := 0; i < 512; i++ {
		c := *(*uint16)(unsafe.Pointer(p + uintptr(i*2)))
		if c == 0 {
			break
		}
		u = append(u, c)
	}
	return syscall.UTF16ToString(u)
}

// findRenderDevice tìm thiết bị phát âm thanh có tên chứa một trong các chuỗi cho trước.
func findRenderDevice(enum uintptr, names []string) (uintptr, string) {
	var coll uintptr
	if int32(comCall(enum, 3, 0 /*eRender*/, 1 /*DEVICE_STATE_ACTIVE*/, uintptr(unsafe.Pointer(&coll)))) < 0 {
		return 0, ""
	}
	defer comRelease(coll)
	var n uint32
	comCall(coll, 3, uintptr(unsafe.Pointer(&n)))
	for i := uint32(0); i < n; i++ {
		var dev uintptr
		if int32(comCall(coll, 4, uintptr(i), uintptr(unsafe.Pointer(&dev)))) < 0 {
			continue
		}
		name := deviceName(dev)
		for _, want := range names {
			if strings.Contains(strings.ToLower(name), strings.ToLower(want)) {
				return dev, name
			}
		}
		comRelease(dev)
	}
	return 0, ""
}

// VirtualMicNames là tên các thiết bị "micro ảo" được hỗ trợ (phát vào đầu Input, ứng dụng thu từ đầu Output).
var VirtualMicNames = []string{"CABLE Input", "VB-Audio Virtual Cable"}

// HasVirtualMic cho biết máy đã cài micro ảo (VB-CABLE) chưa.
func HasVirtualMic() bool {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	enum, err := newEnumerator()
	if err != nil {
		return false
	}
	defer comRelease(enum)
	dev, _ := findRenderDevice(enum, VirtualMicNames)
	if dev != 0 {
		comRelease(dev)
		return true
	}
	return false
}

// PlayToDevice phát PCM vào một thiết bị (micro ảo). ready nhận định dạng của thiết bị và trả về nguồn dữ liệu PCM.
func PlayToDevice(ctx context.Context, names []string, ready func(AudioFormat, string) (io.Reader, error)) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	enum, err := newEnumerator()
	if err != nil {
		return err
	}
	defer comRelease(enum)
	dev, devName := findRenderDevice(enum, names)
	if dev == 0 {
		return fmt.Errorf("chưa cài micro ảo (VB-CABLE)")
	}
	defer comRelease(dev)
	var client uintptr
	if hr := comCall(dev, 3, uintptr(unsafe.Pointer(&iidIAudioClient)), 0x17, 0, uintptr(unsafe.Pointer(&client))); int32(hr) < 0 {
		return fmt.Errorf("Activate 0x%x", uint32(hr))
	}
	defer comRelease(client)
	var pwfx uintptr
	if hr := comCall(client, 8, uintptr(unsafe.Pointer(&pwfx))); int32(hr) < 0 {
		return fmt.Errorf("GetMixFormat 0x%x", uint32(hr))
	}
	defer procCoTaskMemFree.Call(pwfx)
	wfx := (*waveFormatEx)(unsafe.Pointer(pwfx))
	f := AudioFormat{SampleRate: int(wfx.SamplesPerSec), Channels: int(wfx.Channels), Bits: int(wfx.BitsPerSample)}
	switch wfx.FormatTag {
	case 3:
		f.Float = true
	case 0xFFFE:
		f.Float = (*guid)(unsafe.Pointer(pwfx+24)).Data1 == 3
	}
	if hr := comCall(client, 3, 0, 0, 1000000 /*100 ms*/, 0, pwfx, 0); int32(hr) < 0 {
		return fmt.Errorf("Initialize 0x%x", uint32(hr))
	}
	var bufFrames uint32
	comCall(client, 4, uintptr(unsafe.Pointer(&bufFrames)))
	var render uintptr
	if hr := comCall(client, 14, uintptr(unsafe.Pointer(&iidIAudioRenderClient)), uintptr(unsafe.Pointer(&render))); int32(hr) < 0 {
		return fmt.Errorf("GetService(render) 0x%x", uint32(hr))
	}
	defer comRelease(render)

	src, err := ready(f, devName)
	if err != nil {
		return err
	}
	frameBytes := int(wfx.BlockAlign)
	maxQueue := frameBytes * f.SampleRate / 5 // tối đa 200 ms chờ phát → giữ độ trễ thấp
	var mu sync.Mutex
	var queue []byte
	readErr := make(chan error, 1)
	go func() {
		buf := make([]byte, 16384)
		for {
			n, err := src.Read(buf)
			if n > 0 {
				mu.Lock()
				queue = append(queue, buf[:n]...)
				if len(queue) > maxQueue { // bỏ phần cũ nếu dồn quá nhiều
					cut := (len(queue) - maxQueue/2) / frameBytes * frameBytes
					queue = queue[cut:]
				}
				mu.Unlock()
			}
			if err != nil {
				readErr <- err
				return
			}
		}
	}()
	comCall(client, 10) // Start
	defer comCall(client, 11)
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-readErr:
			if err == io.EOF {
				return nil
			}
			return err
		case <-tick.C:
		}
		var padding uint32
		comCall(client, 6, uintptr(unsafe.Pointer(&padding)))
		free := int(bufFrames - padding)
		mu.Lock()
		have := len(queue) / frameBytes
		n := min(free, have)
		if n > 0 {
			var data uintptr
			if int32(comCall(render, 3, uintptr(n), uintptr(unsafe.Pointer(&data)))) >= 0 && data != 0 {
				copy(unsafe.Slice((*byte)(unsafe.Pointer(data)), n*frameBytes), queue[:n*frameBytes])
				comCall(render, 4, uintptr(n), 0)
				queue = queue[n*frameBytes:]
			}
		}
		mu.Unlock()
	}
}

// SetSpeakerMute bật/tắt tiếng loa mặc định của máy host; trả về trạng thái trước đó.
func SetSpeakerMute(mute bool) (bool, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	enum, err := newEnumerator()
	if err != nil {
		return false, err
	}
	defer comRelease(enum)
	var dev uintptr
	if hr := comCall(enum, 4, 0, 0, uintptr(unsafe.Pointer(&dev))); int32(hr) < 0 {
		return false, fmt.Errorf("không có loa mặc định")
	}
	defer comRelease(dev)
	var vol uintptr
	if hr := comCall(dev, 3, uintptr(unsafe.Pointer(&iidIAudioEndpointVolume)), 0x17, 0, uintptr(unsafe.Pointer(&vol))); int32(hr) < 0 {
		return false, fmt.Errorf("IAudioEndpointVolume 0x%x", uint32(hr))
	}
	defer comRelease(vol)
	var prev int32
	comCall(vol, 15, uintptr(unsafe.Pointer(&prev)))
	m := uintptr(0)
	if mute {
		m = 1
	}
	comCall(vol, 14, m, 0)
	return prev != 0, nil
}
