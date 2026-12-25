package main

import "testing"

func TestParseSBCDecodesEveryField(t *testing.T) {
	// the capabilities of a typical speaker: every rate, every mode, every
	// block length, both subband counts, SNR and loudness, bitpool 2..53
	caps, ok := parseSBC([]byte{0xff, 0xff, 0x02, 0x35})
	if !ok {
		t.Fatal("capabilities not parsed")
	}
	if !caps.dual() || caps.minBitpool != 2 || caps.maxBitpool != 53 {
		t.Errorf("caps: dual %v bitpool %d..%d", caps.dual(), caps.minBitpool, caps.maxBitpool)
	}
	// joint stereo only: no dual channel
	if c, _ := parseSBC([]byte{0x31, 0xff, 0x02, 0x35}); c.dual() {
		t.Error("joint stereo only reported as dual channel")
	}
	conf, ok := parseSBC([]byte{0x24, 0x15, 0x02, 0x26})
	if !ok {
		t.Fatal("configuration not parsed")
	}
	if conf.rate() != 44100 || conf.nBlocks() != 16 || conf.nSubbands() != 8 || !conf.dual() || conf.maxBitpool != 38 {
		t.Errorf("conf: rate %d blocks %d subbands %d dual %v bitpool %d",
			conf.rate(), conf.nBlocks(), conf.nSubbands(), conf.dual(), conf.maxBitpool)
	}
	if c, _ := parseSBC([]byte{0x11, 0x88, 0x02, 0x20}); c.rate() != 48000 || c.nBlocks() != 4 || c.nSubbands() != 4 {
		t.Errorf("48 kHz, 4 blocks, 4 subbands: got %d %d %d", c.rate(), c.nBlocks(), c.nSubbands())
	}
}

func TestParseSBCRejectsBadInput(t *testing.T) {
	for _, b := range [][]byte{nil, {0x21, 0x15, 0x02}, {0x00, 0x15, 0x02, 0x35}, {0x21, 0x00, 0x02, 0x35}} {
		if _, ok := parseSBC(b); ok {
			t.Errorf("% x accepted", b)
		}
	}
}

func TestSBCBitrates(t *testing.T) {
	for _, c := range []struct {
		name string
		conf []byte
		kbps int
	}{
		{"Standard: 44.1 kHz joint stereo bitpool 53", []byte{0x21, 0x15, 0x02, 0x35}, 328},
		{"High: 44.1 kHz dual channel bitpool 38", []byte{0x24, 0x15, 0x02, 0x26}, 452},
		{"48 kHz dual channel bitpool 34", []byte{0x14, 0x15, 0x02, 0x22}, 444},
		{"mono 48 kHz bitpool 32", []byte{0x18, 0x15, 0x02, 0x20}, 216},
	} {
		s, ok := parseSBC(c.conf)
		if !ok {
			t.Fatalf("%s: not parsed", c.name)
		}
		if got := s.kbps(); got != c.kbps {
			t.Errorf("%s: %d kbit/s, want %d", c.name, got, c.kbps)
		}
	}
}
