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

	"github.com/godbus/dbus/v5"
)

const (
	a2dpSinkUUID   = "0000110b-0000-1000-8000-00805f9b34fb"
	a2dpSourceUUID = "0000110a-0000-1000-8000-00805f9b34fb"
)

type btDeviceInfo struct {
	Name, Alias string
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
	drops map[string]time.Time // when the phone last ended a connection, by address
}

// droppedByPhone reads BlueZ's signal Device1.Disconnected(reason, message):
// the address if the phone ended the connection. That is the user's doing.
// Any other end says nothing: a device that is put away ends it like one
// that has a problem.
func droppedByPhone(sig *dbus.Signal) (string, bool) {
	if sig == nil || sig.Name != "org.bluez.Device1.Disconnected" || len(sig.Body) < 1 {
		return "", false
	}
	_, dev, found := strings.Cut(string(sig.Path), "/dev_")
	addr := normBtAddr(dev)
	reason, _ := sig.Body[0].(string)
	return addr, found && reBtAddr.MatchString(addr) && reason == "org.bluez.Reason.Local"
}

// dropped: the phone ended the connection of a device since then.
func (b *systemBluez) dropped(addr string, since time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	at, ok := b.drops[addr]
	return ok && !at.Before(since)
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
		if addr, ok := droppedByPhone(sig); ok {
			b.mu.Lock()
			if b.drops == nil {
				b.drops = map[string]time.Time{}
			}
			b.drops[addr] = time.Now()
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
		"org.freedesktop.DBus.ObjectManager.GetManagedObjects", 0).Store(&objs)
	if err != nil {
		// connect again next time (the bus or BlueZ may have restarted)
		b.conn.Close()
		b.conn = nil
		return nil, err
	}
	return objs, nil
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
			info.Name, info.Alias = variantString(d["Name"]), variantString(d["Alias"])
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
