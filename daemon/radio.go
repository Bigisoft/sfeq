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

var radioStart sync.Once

// listenToRadios: only while the quality is looked after (btQualityOn).
func listenToRadios() { radioStart.Do(func() { go watchRadioFeatures() }) }

// watchRadioFeatures listens on every adapter there is. Bluetooth may start
// late, and an adapter that goes (a restart of Bluetooth) ends the listening:
// then it looks for a while for the one that comes back.
func watchRadioFeatures() {
	keepListening(radioAdapters, func(a int) { listenRadio(a, radioLinks{}) }, time.Sleep)
}

func radioAdapters() (res []int) {
	objs, err := liveBluez.objects()
	if err != nil {
		return nil
	}
	for p, ifs := range objs {
		if _, ok := ifs["org.bluez.Adapter1"]; ok {
			if a := adapterOf(string(p)); a >= 0 {
				res = append(res, a)
			}
		}
	}
	return res
}

const (
	radioTries = 30 // every ten seconds
	radioQuick = 5  // listens in a row that end at once: they cannot be read
)

func keepListening(find func() []int, listen func(adapter int), sleep func(time.Duration)) {
	open, ended := map[int]bool{}, make(chan int)
	for quick := 0; quick < radioQuick; {
		for n := 0; n < radioTries && len(open) == 0; n++ {
			for _, a := range find() {
				if !open[a] {
					open[a] = true
					go func() { listen(a); ended <- a }()
				}
			}
			sleep(10 * time.Second)
		}
		if len(open) == 0 {
			return // no Bluetooth, or its events cannot be read here
		}
		at := time.Now()
		delete(open, <-ended)
		if quick++; time.Since(at) > time.Second {
			quick = 0
		}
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
