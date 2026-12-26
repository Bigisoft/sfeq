package main

import "testing"

func TestRadioFeatures(t *testing.T) {
	r := radioLinks{}
	features := func(handle, b3 byte) []byte {
		return []byte{4, 0x0b, 11, 0, handle, 0, 0xbf, 0xfe, 0x8f, b3, 0xd8, 0x3f, 0x5b, 0x87}
	}
	if _, _, ok := r.event(features(2, 0xff)); ok {
		t.Error("connected before we listened: no address, no answer")
	}
	// handle 2, address 00:11:22:AA:BB:CC, the lowest byte first
	r.event([]byte{4, 3, 11, 0, 2, 0, 0xcc, 0xbb, 0xaa, 0x22, 0x11, 0x00, 1, 0})
	if a, fast, ok := r.event(features(2, 0xfe)); !ok || !fast || a != soundcore {
		t.Errorf("with 3 Mbit/s: %q %v %v", a, fast, ok)
	}
	if a, fast, ok := r.event(features(2, 0xfa)); !ok || fast || a != soundcore {
		t.Errorf("2 Mbit/s only: %q %v %v", a, fast, ok)
	}
	bad := features(2, 0xfe)
	bad[3] = 0x02 // no answer from the device
	for _, p := range [][]byte{nil, {4, 0x0b}, {4, 0x0b, 11, 0, 2}, {2, 0, 0, 0}, features(3, 0xfe), bad} {
		if _, _, ok := r.event(p); ok {
			t.Errorf("% x accepted", p)
		}
	}
}
