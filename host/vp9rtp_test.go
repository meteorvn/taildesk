package main

import (
	"testing"

	"github.com/pion/rtp"
)

func TestVP9Fixer(t *testing.T) {
	var f vp9Fixer
	// Khung chính, profile 0: 0b10_0_0_0_0_xx (frame_type = 0)
	key := &rtp.Packet{Payload: []byte{0x0C, 0x82, 0x49, 0x83}} // B|E, rồi đầu khung
	f.fix(key)
	if key.Payload[0]&0x40 != 0 {
		t.Fatalf("khung chính không được có cờ P: %08b", key.Payload[0])
	}
	// Khung phụ thuộc: frame_type = 1 → bit 2 của byte đầu = 1
	inter := &rtp.Packet{Payload: []byte{0x08, 0x86, 0x00}} // B (chưa E)
	f.fix(inter)
	if inter.Payload[0]&0x40 == 0 {
		t.Fatalf("khung phụ thuộc phải có cờ P: %08b", inter.Payload[0])
	}
	cont := &rtp.Packet{Payload: []byte{0x04, 0xAA, 0xBB}} // gói cuối của cùng khung (không có B)
	f.fix(cont)
	if cont.Payload[0]&0x40 == 0 {
		t.Fatalf("mọi gói của khung phụ thuộc đều phải có cờ P")
	}
	// Có picture ID 15 bit
	withPID := &rtp.Packet{Payload: []byte{0x88, 0x80, 0x05, 0x82, 0x49}}
	f.fix(withPID)
	if withPID.Payload[0]&0x40 != 0 {
		t.Fatalf("khung chính có picture ID: không được có cờ P")
	}
	if k, ok := vp9IsKey([]byte{0x86}); !ok || k {
		t.Fatal("0x86 là khung phụ thuộc")
	}
}
