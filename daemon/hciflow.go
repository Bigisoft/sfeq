package main

// How much a Bluetooth adapter has sent, from the kernel's own statistics
// (the ones hciconfig shows; reading them needs no privileges and sends
// nothing). It is the only sign that a device really takes the music: the
// kernel stops sending when the device stops taking data, while the
// transport still looks ready.

import (
	"encoding/binary"
	"regexp"
	"strconv"
	"syscall"
	"unsafe"
)

const (
	afBluetooth   = 31
	btProtoHCI    = 1
	hciGetDevInfo = 0x800448d3
	hciInfoLen    = 92 // struct hci_dev_info
	hciByteTx     = 88 // its stat.byte_tx
)

var reAdapter = regexp.MustCompile(`/hci(\d+)(?:/|$)`)

// adapterOf: 1 for /org/bluez/hci1/dev_..., -1 when there is none.
func adapterOf(path string) int {
	if m := reAdapter.FindStringSubmatch(path); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil {
			return n
		}
	}
	return -1
}

func sentBytes(info []byte) int64 {
	return int64(binary.NativeEndian.Uint32(info[hciByteTx:]))
}

func adapterSent(n int) (int64, bool) {
	fd, err := syscall.Socket(afBluetooth, syscall.SOCK_RAW|syscall.SOCK_CLOEXEC, btProtoHCI)
	if err != nil {
		return 0, false
	}
	defer syscall.Close(fd)
	info := make([]byte, 256)
	binary.NativeEndian.PutUint16(info, uint16(n))
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), hciGetDevInfo, uintptr(unsafe.Pointer(&info[0]))); e != 0 {
		return 0, false
	}
	return sentBytes(info), true
}
