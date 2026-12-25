package main

// Bluetooth music quality: Sailfish plays A2DP with plain SBC (bitpool 53,
// about 330 kbit/s). PulseAudio also offers SBC XQ (the same codec in dual
// channel mode at a higher bitpool: 453 or 552 kbit/s), which most SBC
// devices decode, but never selects it.
//
// The level is chosen per device (by its Bluetooth address):
//  1. the user's level for this device, if set;
//  2. else Standard if the device is in the quirks list (it accepts SBC XQ
//     but plays it as noise, see quirks.go);
//  3. else the default level for all devices;
//  4. then lower, past the levels this device refused and past SBC XQ if
//     its capabilities lack dual channel (when BlueZ tells them).
//
// Switching the codec while the device is still setting up its connection
// breaks it (the A2DP profile disappears until it reconnects), so a card is
// only switched once it has been in A2DP mode for a few seconds, one switch
// at a time. A higher level is tried only once per device while the service
// runs (not again after every call or reconnect): a level the device
// refuses is remembered (also in the settings) and the next lower one is
// tried at the next check. Going down to the target is always allowed: a
// device may reconnect with the level it had before (BlueZ remembers it),
// so after every connect it is switched down when its target is lower.
// Changing the default level forgets all refusals, changing a device's own
// level forgets that device's.

import (
	"errors"
	"log"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

// from best to plain
var btCodecs = []string{"sbc_xq_552", "sbc_xq_453", "sbc"}

const btSettle = 6 * time.Second

var btc struct {
	sync.Mutex
	seen  map[string]time.Time // card -> since when it is in A2DP mode
	tried map[string]bool      // device + "/" + codec, while the service runs
	// the last BlueZ error, logged once and not at every check
	bluezErr string
}

// btLive is what State reports about the connected A2DP device (the first
// one if there are several).
var btLive struct {
	sync.Mutex
	st *btDeviceState
}

type btDeviceState struct {
	Addr     string `json:"addr"`
	Name     string `json:"name"`
	CodecNow string `json:"codecNow"`
	Kbps     int    `json:"kbps"`   // 0: unknown
	Choice   string `json:"choice"` // the user's level for it, "" follows the default
	Reason   string `json:"reason"` // default, choice, quirk, refused or nodual
	card     string // the card it was read from
}

// btDevice is what the service keeps per Bluetooth device, by address.
type btDevice struct {
	Name    string   `json:"name,omitempty"`
	Codec   string   `json:"codec,omitempty"`   // "" follows the default level
	Refused []string `json:"refused,omitempty"` // levels switch-codec rejected
	Told    bool     `json:"told,omitempty"`    // the SBC XQ notification was shown
}

func btCodecWanted() string {
	mu.Lock()
	defer mu.Unlock()
	switch cur.BtCodec {
	case "sbc_xq_552", "sbc_xq_453":
		return cur.BtCodec
	}
	return "sbc"
}

type btCard struct{ name, desc string }

var reCardDesc = regexp.MustCompile(`(?m)^\s+(?:bluez\.alias|device\.description) = "(.*)"$`)

// a2dpCards returns the Bluetooth cards that play music now (A2DP).
func a2dpCards() []btCard {
	out, err := pactl("list", "cards")
	if err != nil {
		return nil
	}
	var cards []btCard
	for _, blk := range strings.Split(out, "Card #") {
		if m := reCardBlock.FindStringSubmatch(blk); m != nil && m[2] == "a2dp_sink" {
			c := btCard{name: m[1]}
			if d := reCardDesc.FindStringSubmatch(blk); d != nil {
				c.desc = d[1]
			}
			cards = append(cards, c)
		}
	}
	return cards
}

func cardCodec(card string) string {
	out, err := pactl("send-message", "/card/"+card+"/bluez", "get-codec")
	if err != nil {
		return ""
	}
	return strings.Trim(strings.TrimSpace(out), `"`)
}

func codecRank(c string) int {
	for i, x := range btCodecs {
		if x == c {
			return i
		}
	}
	return -1
}

var reBtAddr = regexp.MustCompile(`^[0-9A-F]{2}(:[0-9A-F]{2}){5}$`)

// cardAddr: the Bluetooth address of bluez_card.XX_XX_XX_XX_XX_XX, "" if
// the name is not one.
func cardAddr(card string) string {
	a, ok := strings.CutPrefix(card, "bluez_card.")
	if !ok {
		return ""
	}
	a = normBtAddr(a)
	if !reBtAddr.MatchString(a) {
		return ""
	}
	return a
}

type btTargetIn struct {
	choice          string   // the user's level for this device, "" follows the default
	global          string   // the default level for all devices
	noXQ            bool     // listed in the quirks file
	refused         []string // levels this device refused
	capsKnown, dual bool     // its capabilities are known; it can do dual channel
}

// pickTarget returns the level a device should play and why.
func pickTarget(in btTargetIn) (string, string) {
	t, why := in.global, "default"
	switch {
	case in.choice != "":
		t, why = in.choice, "choice"
	case in.noXQ:
		t, why = "sbc", "quirk"
	}
	if codecRank(t) < 0 {
		t = "sbc"
	}
	for t != "sbc" {
		switch {
		case slices.Contains(in.refused, t):
			why = "refused"
		case in.capsKnown && !in.dual:
			why = "nodual"
		default:
			return t, why
		}
		t = btCodecs[codecRank(t)+1]
	}
	return t, why
}

// nextSwitch returns the codec to switch to now, "" for none: down to the
// target always, up only to a level not tried yet, the best first, and
// never below what plays.
func nextSwitch(have, target string, tried func(string) bool) string {
	hr, tr := codecRank(have), codecRank(target)
	if hr < 0 || tr < 0 || hr == tr {
		return ""
	}
	if tr > hr {
		return target
	}
	for _, c := range btCodecs[tr:hr] {
		if !tried(c) {
			return c
		}
	}
	return ""
}

// btDeviceRecord returns a copy of the record of a device.
func btDeviceRecord(addr string) btDevice {
	mu.Lock()
	defer mu.Unlock()
	d := cur.BtDevices[addr]
	d.Refused = slices.Clone(d.Refused)
	return d
}

// updateBtDevice changes the record of a device and saves the settings.
// The map is replaced, never changed in place, so copies of the settings
// taken earlier stay as they were.
func updateBtDevice(addr string, fn func(*btDevice)) error {
	mu.Lock()
	m := make(map[string]btDevice, len(cur.BtDevices)+1)
	for k, d := range cur.BtDevices {
		m[k] = d
	}
	d := m[addr]
	d.Refused = slices.Clone(d.Refused)
	fn(&d)
	m[addr] = d
	cur.BtDevices = m
	s := cur
	mu.Unlock()
	return save(s)
}

// withoutRefusals returns a copy of the device records with every refusal
// forgotten.
func withoutRefusals(m map[string]btDevice) map[string]btDevice {
	if m == nil {
		return nil
	}
	out := make(map[string]btDevice, len(m))
	for k, d := range m {
		d.Refused = nil
		out[k] = d
	}
	return out
}

// checkBtCodec runs on card events and when the user changes a level.
func checkBtCodec() {
	btc.Lock()
	defer btc.Unlock()
	if btc.seen == nil {
		btc.seen = map[string]time.Time{}
	}
	if btc.tried == nil {
		btc.tried = map[string]bool{}
	}
	btLive.Lock()
	prev := btLive.st
	btLive.Unlock()
	var live *btDeviceState
	quirks := loadQuirks(quirkPaths...)
	present := map[string]bool{}
	for _, card := range a2dpCards() {
		present[card.name] = true
		since, ok := btc.seen[card.name]
		if !ok {
			btc.seen[card.name] = time.Now()
			time.AfterFunc(btSettle+time.Second, checkBtCodec)
			continue
		}
		if time.Since(since) < btSettle {
			if live == nil && prev != nil && prev.card == card.name {
				live = prev // settling after a switch: keep showing it
			}
			continue
		}
		have := cardCodec(card.name)
		if codecRank(have) < 0 {
			continue // unknown codec or not ready: leave it alone
		}
		addr := cardAddr(card.name)
		key := addr
		var info btDeviceInfo
		if addr == "" {
			key = card.name
		} else if i, err := bluez.lookup(addr); err != nil {
			if err.Error() != btc.bluezErr {
				btc.bluezErr = err.Error()
				log.Printf("bluetooth music: BlueZ: %v (going by the card's name)", err)
			}
		} else {
			info = i
			btc.bluezErr = ""
		}
		// the quirks list holds the device's own name; without BlueZ the
		// card's name for it is the best there is
		match := info.Name
		if match == "" {
			match = card.desc
		}
		name := info.Alias
		if name == "" {
			name = match
		}
		deviceNames.add(card.desc, match, name)
		rec := btDeviceRecord(key)
		target, why := pickTarget(btTargetIn{choice: rec.Codec, global: btCodecWanted(),
			noXQ: quirkNo(quirks, "sbc-xq", match, addr), refused: rec.Refused,
			capsKnown: info.capsKnown, dual: info.dual})
		if name != "" && rec.Name != name {
			if err := updateBtDevice(key, func(d *btDevice) { d.Name = name }); err != nil {
				log.Printf("settings: %v", err)
			}
		}
		if live == nil {
			live = &btDeviceState{Addr: key, Name: name, CodecNow: have, Choice: rec.Codec, Reason: why, card: card.name}
			if info.confOK {
				live.Kbps = info.conf.kbps()
			}
		}
		next := nextSwitch(have, target, func(c string) bool { return btc.tried[key+"/"+c] })
		if next == "" {
			continue
		}
		btc.tried[key+"/"+next] = true
		// the switch recreates the card's sink: keep the music playing
		err := switchCard(card.name, func() error {
			_, err := pactl("send-message", "/card/"+card.name+"/bluez", "switch-codec", `"`+next+`"`)
			return err
		})
		if err != nil {
			log.Printf("bluetooth music: %s refused %s: %v", card.name, next, err)
			if next != "sbc" {
				if err := updateBtDevice(key, func(d *btDevice) {
					if !slices.Contains(d.Refused, next) {
						d.Refused = append(d.Refused, next)
					}
				}); err != nil {
					log.Printf("settings: %v", err)
				}
				time.AfterFunc(btSettle, checkBtCodec) // next lower level
			}
			continue
		}
		log.Printf("bluetooth music: %s switched from %s to %s (%s)", card.name, have, next, why)
		// the switch recreates the card's sink; settle again before any
		// further step, then look again
		btc.seen[card.name] = time.Now()
		time.AfterFunc(btSettle+time.Second, checkBtCodec)
		if next != "sbc" && !rec.Told && addr != "" {
			if err := notifyXQ(addr, name); err != nil {
				log.Printf("bluetooth music: notification: %v", err)
			} else if err := updateBtDevice(key, func(d *btDevice) { d.Told = true }); err != nil {
				log.Printf("settings: %v", err)
			}
		}
	}
	// devices that are gone or left music mode settle again when back
	for card := range btc.seen {
		if !present[card] {
			delete(btc.seen, card)
		}
	}
	btLive.Lock()
	btLive.st = live
	btLive.Unlock()
}

// resetBtCodecTries: the user changed the default level, let every level
// be tried again.
func resetBtCodecTries() {
	btc.Lock()
	btc.tried = map[string]bool{}
	btc.Unlock()
}

// resetBtDeviceTries: the user changed one device's level.
func resetBtDeviceTries(addr string) {
	btc.Lock()
	defer btc.Unlock()
	for k := range btc.tried {
		if strings.HasPrefix(k, addr+"/") {
			delete(btc.tried, k)
		}
	}
}

// SetBtDeviceCodec sets the level of one Bluetooth device: "" follows the
// default level, else sbc, sbc_xq_453 or sbc_xq_552. It also forgets the
// levels that device refused, so they are tried again. The notification
// after the first switch to SBC XQ calls it with "sbc".
func (api) SetBtDeviceCodec(addr, codec string) *dbus.Error {
	a := normBtAddr(addr)
	if !reBtAddr.MatchString(a) {
		return dbus.MakeFailedError(errors.New("not a Bluetooth address: " + addr))
	}
	if codec != "" && codecRank(codec) < 0 {
		return dbus.MakeFailedError(errors.New("unknown level: " + codec))
	}
	err := updateBtDevice(a, func(d *btDevice) {
		d.Codec = codec
		d.Refused = nil
	})
	resetBtDeviceTries(a)
	go checkBtCodec()
	if err != nil {
		return dbus.MakeFailedError(err)
	}
	return nil
}

// currentBtDevice: a copy of the connected A2DP device's state, nil when
// none.
func currentBtDevice() *btDeviceState {
	btLive.Lock()
	defer btLive.Unlock()
	if btLive.st == nil {
		return nil
	}
	st := *btLive.st
	return &st
}
