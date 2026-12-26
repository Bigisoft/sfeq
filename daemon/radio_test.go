package main

import (
	"testing"
	"time"
)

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

func TestRadioListensAgainAfterARestartOfBluetooth(t *testing.T) {
	stop := make(chan bool)
	heard := make(chan int, 10)
	adapter := make(chan int, 1)
	adapter <- 0
	now := 0
	done := make(chan bool)
	go func() {
		defer close(done)
		keepListening(func() []int {
			select {
			case now = <-adapter:
			default:
			}
			if now < 0 {
				return nil
			}
			return []int{now}
		}, func(a int) { heard <- a; <-stop }, func(time.Duration) { time.Sleep(time.Millisecond) })
	}()
	if a := <-heard; a != 0 {
		t.Fatal(a)
	}
	adapter <- 1
	stop <- true // the adapter went away
	select {
	case a := <-heard:
		if a != 1 {
			t.Errorf("adapter %d", a)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("it never listens again")
	}
	adapter <- -1
	stop <- true
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Error("without Bluetooth it must not look for ever")
	}
}

func TestRadioThatCannotBeRead(t *testing.T) {
	n, done := 0, make(chan bool)
	go func() {
		defer close(done)
		keepListening(func() []int { return []int{0} }, func(int) { n++ }, func(time.Duration) { time.Sleep(time.Millisecond) })
	}()
	select {
	case <-done:
		if n > radioQuick {
			t.Errorf("tried %d times", n)
		}
	case <-time.After(5 * time.Second):
		t.Error("tries for ever")
	}
}
