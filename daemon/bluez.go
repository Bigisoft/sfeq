package main

// What BlueZ knows about a Bluetooth device, read on the system bus with
// org.freedesktop.DBus.ObjectManager.GetManagedObjects on org.bluez (no
// object path is assumed; the device is found by its address):
//   - Device1 Name (what the device calls itself, used for the quirks list)
//     and Alias (the name the user sees, may be renamed);
//   - the device's remote SBC endpoints (MediaEndpoint1 Capabilities):
//     whether it can play SBC XQ and at what bitrate. Older BlueZ versions
//     do not export them; the capabilities are unknown then;
//   - the A2DP transport (MediaTransport1 Configuration): the mode and
//     bitpool really in use, so the true bitrate.

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/godbus/dbus/v5"
)

const (
	a2dpSinkUUID   = "0000110b-0000-1000-8000-00805f9b34fb"
	a2dpSourceUUID = "0000110a-0000-1000-8000-00805f9b34fb"
)

type btDeviceInfo struct {
	Name, Alias string
	connected   bool
	caps        []sbcInfo // of its SBC endpoints; none: not known
	conf        sbcInfo   // the transport's configuration, if confOK
	confOK      bool
	adapter     int    // the number of its Bluetooth adapter, -1 unknown
	transport   string // the transport's state: idle, pending or active
}

// bluezSource is what the codec check asks; tests replace it.
type bluezSource interface {
	lookup(addr string) (btDeviceInfo, error)
}

var (
	liveBluez             = &systemBluez{}
	bluez     bluezSource = liveBluez
)

type systemBluez struct {
	mu    sync.Mutex
	conn  *dbus.Conn
	drops map[string]btDrop    // the last end of a connection, by address
	since map[string]time.Time // when a device connected, as far as it was seen
}

type btDrop struct {
	reason string
	at     time.Time
}

// Why a connection ended, as far as it says something: the device did not
// answer any more. One that was ended by either side says nothing.
const dropTimeout = "org.bluez.Reason.Timeout"

// dropReason reads BlueZ's signal Device1.Disconnected(reason, message).
func dropReason(sig *dbus.Signal) (addr, reason string) {
	if sig == nil || sig.Name != "org.bluez.Device1.Disconnected" || len(sig.Body) < 1 {
		return "", ""
	}
	_, dev, _ := strings.Cut(string(sig.Path), "/dev_")
	if addr = normBtAddr(dev); !reBtAddr.MatchString(addr) {
		return "", ""
	}
	reason, _ = sig.Body[0].(string)
	return addr, reason
}

// dropped: why the connection of a device ended since then, "" unknown.
func (b *systemBluez) dropped(addr string, since time.Time) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if d := b.drops[addr]; !d.at.Before(since) {
		return d.reason
	}
	return ""
}

// connection reads Device1's Connected from a signal about its properties.
func connection(sig *dbus.Signal) (addr string, on, ok bool) {
	if sig == nil || sig.Name != "org.freedesktop.DBus.Properties.PropertiesChanged" || len(sig.Body) < 2 {
		return "", false, false
	}
	if i, _ := sig.Body[0].(string); i != "org.bluez.Device1" {
		return "", false, false
	}
	m, _ := sig.Body[1].(map[string]dbus.Variant)
	on, ok = m["Connected"].Value().(bool)
	_, dev, _ := strings.Cut(string(sig.Path), "/dev_")
	addr = normBtAddr(dev)
	return addr, on, ok && reBtAddr.MatchString(addr)
}

func (b *systemBluez) connected(addr string, on bool, now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.since == nil {
		b.since = map[string]time.Time{}
	}
	if delete(b.since, addr); on {
		b.since[addr] = now
	}
}

// connectedFor: how long the device is connected, ok false: not seen.
func (b *systemBluez) connectedFor(addr string, now time.Time) (d time.Duration, ok bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	t, ok := b.since[addr]
	return now.Sub(t), ok
}

// watchDrops listens on a connection of its own; the system bus outlives
// the service.
func (b *systemBluez) watchDrops() {
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		return
	}
	ch := make(chan *dbus.Signal, 16)
	conn.Signal(ch)
	if err := conn.AddMatchSignal(dbus.WithMatchSender("org.bluez"), dbus.WithMatchInterface("org.bluez.Device1"),
		dbus.WithMatchMember("Disconnected")); err != nil {
		conn.Close()
		return
	}
	for sig := range ch {
		if addr, reason := dropReason(sig); addr != "" {
			b.mu.Lock()
			if b.drops == nil {
				b.drops = map[string]btDrop{}
			}
			b.drops[addr] = btDrop{reason, time.Now()}
			b.mu.Unlock()
		}
	}
}

func (b *systemBluez) lookup(addr string) (btDeviceInfo, error) {
	objs, err := b.objects()
	if err != nil {
		return btDeviceInfo{}, err
	}
	info, ok := deviceInfo(objs, addr)
	if !ok {
		return btDeviceInfo{}, errors.New("BlueZ does not know " + addr)
	}
	return info, nil
}

func (b *systemBluez) objects() (map[dbus.ObjectPath]map[string]map[string]dbus.Variant, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.conn == nil {
		c, err := dbus.ConnectSystemBus()
		if err != nil {
			return nil, err
		}
		b.conn = c
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var objs map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	err := b.conn.Object("org.bluez", "/").CallWithContext(ctx,
		"org.freedesktop.DBus.ObjectManager.GetManagedObjects", dbus.FlagNoAutoStart).Store(&objs)
	if err != nil {
		// connect again next time (the bus or BlueZ may have restarted)
		b.conn.Close()
		b.conn = nil
		return nil, err
	}
	return objs, nil
}

// owner is the name of the BlueZ that runs now on the bus, another one after it
// ended and was started again; "none", or runUnknown when the bus does not say.
// It has a connection of its own: the other one is closed when BlueZ is slow.
func (b *systemBluez) owner() string {
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		return runUnknown
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var name string
	if err := conn.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.GetNameOwner", 0, "org.bluez").Store(&name); bluezGone(err) {
		return "none"
	} else if err != nil {
		return runUnknown
	}
	return name
}

// bluezGone: BlueZ does not run. It is not started by asking it: every call to
// it says so (FlagNoAutoStart), and the bus answers with one of these.
func bluezGone(err error) bool {
	var e dbus.Error
	return errors.As(err, &e) && (e.Name == "org.freedesktop.DBus.Error.ServiceUnknown" ||
		e.Name == "org.freedesktop.DBus.Error.NameHasNoOwner")
}

// cleanName makes a device's name safe to show: anyone can give a device one, and
// a text that looks like markup may be taken for it and load something from the
// web. Only a "<" that could begin a tag is replaced, by a sign that looks like it.
func cleanName(s string) string {
	r := []rune(s)
	for i, c := range r {
		if unicode.IsControl(c) {
			r[i] = ' '
		}
	}
	for i, c := range r {
		rest := string(r[i+1:])
		if c == '<' && (strings.Contains(rest, ">") ||
			strings.IndexFunc(strings.TrimSpace(rest), func(n rune) bool { return unicode.IsLetter(n) || strings.ContainsRune("/!?", n) }) == 0) {
			r[i] = '\u2039'
		}
	}
	return string(r)
}

func variantString(v dbus.Variant) string { s, _ := v.Value().(string); return s }
func variantBytes(v dbus.Variant) []byte  { b, _ := v.Value().([]byte); return b }

// isSBC: the codec of an endpoint or transport is SBC (0) and, when given,
// its UUID is the A2DP sink (the device plays what the phone sends).
func isSBC(props map[string]dbus.Variant) bool {
	c, ok := props["Codec"].Value().(byte)
	if !ok || c != 0 {
		return false
	}
	u := variantString(props["UUID"])
	return u == "" || strings.EqualFold(u, a2dpSinkUUID)
}

// isSBCTransport: a transport carries the UUID of the phone's own endpoint,
// which is the source of the music.
func isSBCTransport(props map[string]dbus.Variant) bool {
	c, ok := props["Codec"].Value().(byte)
	u := variantString(props["UUID"])
	return ok && c == 0 && (u == "" || strings.EqualFold(u, a2dpSourceUUID))
}

// deviceInfo finds the device with this address in GetManagedObjects'
// answer, and its endpoints and transport: the objects below it or naming
// it as their Device.
func deviceInfo(objs map[dbus.ObjectPath]map[string]map[string]dbus.Variant, addr string) (btDeviceInfo, bool) {
	var info btDeviceInfo
	var dev dbus.ObjectPath
	for p, ifs := range objs {
		if d, ok := ifs["org.bluez.Device1"]; ok && strings.EqualFold(variantString(d["Address"]), addr) {
			dev = p
			info.Name, info.Alias = variantString(d["Name"]), cleanName(variantString(d["Alias"]))
			info.connected, _ = d["Connected"].Value().(bool)
			break
		}
	}
	if dev == "" {
		return info, false
	}
	info.adapter = adapterOf(string(dev))
	for p, ifs := range objs {
		belongs := func(props map[string]dbus.Variant) bool {
			if d, ok := props["Device"].Value().(dbus.ObjectPath); ok {
				return d == dev
			}
			return strings.HasPrefix(string(p), string(dev)+"/")
		}
		if e, ok := ifs["org.bluez.MediaEndpoint1"]; ok && belongs(e) && isSBC(e) {
			if s, ok := parseSBC(variantBytes(e["Capabilities"])); ok {
				info.caps = append(info.caps, s)
			}
		}
		if t, ok := ifs["org.bluez.MediaTransport1"]; ok && belongs(t) && isSBCTransport(t) {
			info.transport = variantString(t["State"])
			if s, ok := parseSBC(variantBytes(t["Configuration"])); ok {
				info.conf, info.confOK = s, true
			}
		}
	}
	return info, true
}
