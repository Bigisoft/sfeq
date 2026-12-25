package main

// Whether a device's radio has the 3 Mbit/s mode of Bluetooth (EDR).
// PulseAudio lays the highest level out for it, so without it that level is
// more likely not to work. The phone asks every device for its features when
// it connects; the kernel shows that answer to anyone who listens, so
// nothing is sent and no privileges are needed.

import (
	"encoding/binary"
	"fmt"
	"sync"
	"time"
)

const (
	hciConnected = 0x03 // Connection Complete
	hciFeatures  = 0x0b // Read Remote Supported Features Complete
)

// radioLinks: the address behind each connection handle of an adapter.
type radioLinks map[uint16]string

// event takes one HCI event packet; ok: fast is known for addr.
func (r radioLinks) event(p []byte) (addr string, fast, ok bool) {
	if len(p) < 3 || p[0] != 4 || len(p) < 3+int(p[2]) {
		return "", false, false
	}
	d := p[3 : 3+int(p[2])]
	switch p[1] {
	case hciConnected:
		if len(d) >= 9 && d[0] == 0 {
			r[binary.LittleEndian.Uint16(d[1:])&0x0fff] = fmt.Sprintf("%02X:%02X:%02X:%02X:%02X:%02X", d[8], d[7], d[6], d[5], d[4], d[3])
		}
	case hciFeatures:
		if len(d) >= 11 && d[0] == 0 {
			a, known := r[binary.LittleEndian.Uint16(d[1:])&0x0fff]
			return a, d[6]&0x04 != 0, known
		}
	}
	return "", false, false
}

var radios struct {
	sync.Mutex
	fast map[string]string // yes or no, by address
}

func radioFast(addr string) string {
	radios.Lock()
	defer radios.Unlock()
	return radios.fast[addr]
}

// watchRadioFeatures listens on every adapter BlueZ has.
func watchRadioFeatures() {
	open := map[int]bool{}
	for n := 0; n < 30 && len(open) == 0; n++ {
		if objs, err := liveBluez.objects(); err == nil {
			for p, ifs := range objs {
				if _, ok := ifs["org.bluez.Adapter1"]; !ok {
					continue
				}
				if a := adapterOf(string(p)); a >= 0 && !open[a] {
					open[a] = true
					go listenRadio(a, radioLinks{})
				}
			}
		}
		time.Sleep(10 * time.Second)
	}
}

func listenRadio(adapter int, links radioLinks) {
	_ = radioEvents(adapter, []int{hciConnected, hciFeatures}, func(p []byte) {
		addr, fast, ok := links.event(p)
		if !ok {
			return
		}
		radios.Lock()
		defer radios.Unlock()
		if radios.fast == nil {
			radios.fast = map[string]string{}
		}
		radios.fast[addr] = map[bool]string{true: "yes", false: "no"}[fast]
	})
}
