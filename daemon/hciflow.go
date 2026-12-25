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
	hciFilter     = 2  // socket option HCI_FILTER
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

// radioEvents calls fn with every HCI event packet of these kinds until the
// adapter goes away. It only listens.
func radioEvents(adapter int, events []int, fn func([]byte)) error {
	fd, err := syscall.Socket(afBluetooth, syscall.SOCK_RAW|syscall.SOCK_CLOEXEC, btProtoHCI)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	filter := make([]byte, 16) // struct hci_filter: packet types, events, opcode
	binary.NativeEndian.PutUint32(filter, 1<<4)
	var mask uint64
	for _, e := range events {
		mask |= 1 << e
	}
	binary.NativeEndian.PutUint32(filter[4:], uint32(mask))
	binary.NativeEndian.PutUint32(filter[8:], uint32(mask>>32))
	if err := syscall.SetsockoptString(fd, 0, hciFilter, string(filter)); err != nil {
		return err
	}
	addr := make([]byte, 6) // struct sockaddr_hci: family, device, channel 0 (raw)
	binary.NativeEndian.PutUint16(addr, afBluetooth)
	binary.NativeEndian.PutUint16(addr[2:], uint16(adapter))
	if _, _, e := syscall.Syscall(syscall.SYS_BIND, uintptr(fd), uintptr(unsafe.Pointer(&addr[0])), uintptr(len(addr))); e != 0 {
		return e
	}
	buf := make([]byte, 512)
	for {
		n, err := syscall.Read(fd, buf)
		if err == syscall.EINTR {
			continue
		}
		if err != nil || n <= 0 {
			return err
		}
		fn(buf[:n])
	}
}
