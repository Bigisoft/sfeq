package main

// SBC codec information as A2DP carries it in 4 bytes, both for what a
// device can do (its capabilities: several bits set per field) and for what
// a connection uses (its configuration: one bit per field):
//
//	byte 0: high nibble sampling rate (0x80 16 kHz, 0x40 32 kHz, 0x20
//	        44.1 kHz, 0x10 48 kHz), low nibble channel mode (0x08 mono,
//	        0x04 dual channel, 0x02 stereo, 0x01 joint stereo)
//	byte 1: high nibble block length (0x80 4, 0x40 8, 0x20 12, 0x10 16),
//	        then subbands (0x08 4, 0x04 8) and allocation (0x02 SNR, 0x01
//	        loudness)
//	byte 2: minimum bitpool, byte 3: maximum bitpool
//
// SBC XQ is SBC in dual channel mode with a high bitpool per channel; a
// speaker without dual channel cannot play it.

import "math"

const (
	sbcMono   = 0x08
	sbcDual   = 0x04
	sbcStereo = 0x02
	sbcJoint  = 0x01
)

type sbcInfo struct {
	freq, mode, blocks, subbands byte // the bit masks, unshifted
	minBitpool, maxBitpool       int
}

func parseSBC(b []byte) (sbcInfo, bool) {
	if len(b) < 4 {
		return sbcInfo{}, false
	}
	s := sbcInfo{freq: b[0] & 0xf0, mode: b[0] & 0x0f, blocks: b[1] & 0xf0, subbands: b[1] & 0x0c,
		minBitpool: int(b[2]), maxBitpool: int(b[3])}
	if s.freq == 0 || s.mode == 0 || s.blocks == 0 || s.subbands == 0 {
		return sbcInfo{}, false
	}
	return s, true
}

// dual: dual channel is (one of) the channel mode(s).
func (s sbcInfo) dual() bool { return s.mode&sbcDual != 0 }

// rate, nBlocks and nSubbands read a configuration (one bit per field).
func (s sbcInfo) rate() int {
	switch {
	case s.freq&0x80 != 0:
		return 16000
	case s.freq&0x40 != 0:
		return 32000
	case s.freq&0x20 != 0:
		return 44100
	case s.freq&0x10 != 0:
		return 48000
	}
	return 0
}

func (s sbcInfo) nBlocks() int {
	switch {
	case s.blocks&0x80 != 0:
		return 4
	case s.blocks&0x40 != 0:
		return 8
	case s.blocks&0x20 != 0:
		return 12
	case s.blocks&0x10 != 0:
		return 16
	}
	return 0
}

func (s sbcInfo) nSubbands() int {
	switch {
	case s.subbands&0x08 != 0:
		return 4
	case s.subbands&0x04 != 0:
		return 8
	}
	return 0
}

// kbps is the bitrate of a configuration at its bitpool (the maximum one),
// by the frame length formulas of the A2DP specification. 0 when unknown.
func (s sbcInfo) kbps() int {
	fs, blocks, sub, bp := s.rate(), s.nBlocks(), s.nSubbands(), s.maxBitpool
	if fs == 0 || blocks == 0 || sub == 0 || bp == 0 {
		return 0
	}
	ch := 2
	if s.mode&sbcMono != 0 {
		ch = 1
	}
	frame := 4 + 4*sub*ch/8
	if s.mode&(sbcMono|sbcDual) != 0 {
		frame += ceilDiv(blocks*ch*bp, 8)
	} else {
		join := 0
		if s.mode&sbcJoint != 0 && s.mode&sbcStereo == 0 {
			join = 1
		}
		frame += ceilDiv(join*sub+blocks*bp, 8)
	}
	return int(math.Round(8 * float64(frame) * float64(fs) / float64(sub*blocks) / 1000))
}

func ceilDiv(a, b int) int { return (a + b - 1) / b }
