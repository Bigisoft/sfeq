package main

// What BlueZ says about the devices for music, and the ones that are connected
// but silent. Nothing here changes a connection: that is the user's to do, and
// the app says what helps.

import (
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

type btLink struct {
	addr, name string
	adapter    string // the address of the phone's adapter
	connected  bool
	music      bool // its music channel (a transport) exists
	noOut      bool // the sound service has no output for it (btgone.go)
}

func variantBool(v dbus.Variant) bool { b, _ := v.Value().(bool); return b }

func btLinks(objs map[dbus.ObjectPath]map[string]map[string]dbus.Variant) []btLink {
	var res []btLink
	for p, ifs := range objs {
		d, ok := ifs["org.bluez.Device1"]
		if !ok {
			continue
		}
		uuids, _ := d["UUIDs"].Value().([]string)
		if !slices.ContainsFunc(uuids, func(u string) bool { return strings.EqualFold(u, a2dpSinkUUID) }) {
			continue
		}
		l := btLink{addr: strings.ToUpper(variantString(d["Address"])), name: cleanName(variantString(d["Alias"])),
			connected: variantBool(d["Connected"])}
		if a, ok := d["Adapter"].Value().(dbus.ObjectPath); ok {
			l.adapter = strings.ToUpper(variantString(objs[a]["org.bluez.Adapter1"]["Address"]))
		}
		for tp, tifs := range objs {
			if _, ok := tifs["org.bluez.MediaTransport1"]; ok && strings.HasPrefix(string(tp), string(p)+"/") {
				l.music = true
			}
		}
		res = append(res, l)
	}
	return res
}

func (b *systemBluez) links() ([]btLink, error) {
	objs, err := b.objects()
	return btLinks(objs), err
}

// inCall: a call rings or runs, or nobody could say. All that would take a
// Bluetooth device away from what it does asks here first.
func inCall() bool {
	if s, err := liveBluez.callState(); err == nil && s != "" && s != "none" {
		return true
	}
	return maybeCall()
}

// ---------- connected, but no sound can go to it ----------

const silentFor = 10 * time.Second // the channel may take some seconds after connecting

// noMusic: since when a connected device has no music channel, or one the
// sound service cannot use, by address.
type noMusic map[string]time.Time

// refresh forgets what was seen only for a moment when nobody has looked for
// a while: it may have been fine in between.
func (n noMusic) refresh(looked, now time.Time) {
	for a, since := range n {
		if now.Sub(looked) > 3*silentFor/2 && looked.Sub(since) < silentFor {
			delete(n, a)
		}
	}
}

// look returns the addresses of the devices that have been without one for
// a while.
func (n noMusic) look(links []btLink, now time.Time) []string {
	var res []string
	for _, l := range links {
		if !l.connected || l.music && !l.noOut {
			delete(n, l.addr)
			continue
		}
		since, ok := n[l.addr]
		if !ok {
			n[l.addr], since = now, now
		}
		if now.Sub(since) >= silentFor {
			res = append(res, l.addr)
		}
	}
	return res
}

// btSilent is what State says about such a device.
type btSilent struct {
	Addr string `json:"addr"`
	Name string `json:"name"`
}

var silence struct {
	sync.Mutex
	quiet  noMusic
	looked time.Time
	last   []btSilent // what it said then
}

// silentDevices lists them, and all connected ones by address.
func silentDevices() ([]btSilent, map[string]bool) {
	links, err := liveBluez.links()
	if err != nil {
		return nil, nil
	}
	linked := map[string]bool{}
	for _, l := range links {
		if l.connected {
			linked[l.addr] = true
		}
	}
	known := markNoOutput(links)
	silence.Lock()
	defer silence.Unlock()
	if !known { // the sound service is busy: as it was, for those still there
		return slices.DeleteFunc(slices.Clone(silence.last), func(s btSilent) bool { return !linked[s.Addr] }), linked
	}
	if silence.quiet == nil {
		silence.quiet = noMusic{}
	}
	now := time.Now()
	silence.quiet.refresh(silence.looked, now)
	silence.looked = now
	var res []btSilent
	for _, a := range silence.quiet.look(links, now) {
		for _, l := range links {
			if l.addr == a {
				res = append(res, btSilent{Addr: a, Name: l.name})
			}
		}
	}
	if len(res) > len(silence.last) {
		log.Printf("bluetooth music: a device is connected, but no sound can go to it")
	}
	silence.last = slices.Clone(res)
	return res, linked
}
