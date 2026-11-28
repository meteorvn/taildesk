//go:build !tdtest

package main

// testMode chỉ bật khi build với `-tags tdtest` (chạy thử host trên Linux/CI, không có trong bản phát hành).
const testMode = false
