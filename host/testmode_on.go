//go:build tdtest

package main

// Bản chạy thử: `go build -tags tdtest`. Thay màn hình bằng hình mẫu của FFmpeg và coi mọi địa chỉ
// là mạng nội bộ, để chạy trọn một phiên WebRTC thật (pion + FFmpeg + trình duyệt) trên máy không có Windows.
const testMode = true
