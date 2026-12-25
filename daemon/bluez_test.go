package main

import (
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

type objs = map[dbus.ObjectPath]map[string]map[string]dbus.Variant

func v(x interface{}) dbus.Variant { return dbus.MakeVariant(x) }

const testDev = "/org/bluez/hci0/dev_00_11_22_AA_BB_CC"

func testObjects(caps []byte) objs {
	o := objs{
		"/org/bluez/hci0": {"org.bluez.Adapter1": {"Address": v("99:99:99:99:99:99")}},
		testDev: {"org.bluez.Device1": {
			"Address": v("00:11:22:AA:BB:CC"), "Name": v("SoundCore 2"), "Alias": v("Kitchen")}},
		"/org/bluez/hci0/dev_00_11_22_AA_BB_DD": {"org.bluez.Device1": {
			"Address": v("00:11:22:AA:BB:DD"), "Name": v("Other")}},
		// the transport, with the negotiated configuration
		testDev + "/fd3": {"org.bluez.MediaTransport1": {
			"Device": v(dbus.ObjectPath(testDev)), "Codec": v(byte(0)),
			// BlueZ gives the phone's own endpoint here: it is the source
			"UUID":          v("0000110a-0000-1000-8000-00805f9b34fb"),
			"State":         v("active"),
			"Configuration": v([]byte{0x24, 0x15, 0x02, 0x26})}},
		// a remote AAC endpoint: ignored
		testDev + "/sep2": {"org.bluez.MediaEndpoint1": {
			"Codec": v(byte(2)), "UUID": v("0000110b-0000-1000-8000-00805f9b34fb"),
			"Capabilities": v([]byte{0x80, 0x01, 0x8c, 0x84, 0xe2, 0x00})}},
		// another device's endpoint: ignored
		"/org/bluez/hci0/dev_00_11_22_AA_BB_DD/sep1": {"org.bluez.MediaEndpoint1": {
			"Codec": v(byte(0)), "Capabilities": v([]byte{0xff, 0xff, 0x02, 0x35})}},
	}
	if caps != nil {
		o[testDev+"/sep1"] = map[string]map[string]dbus.Variant{"org.bluez.MediaEndpoint1": {
			"Codec": v(byte(0)), "UUID": v("0000110B-0000-1000-8000-00805F9B34FB"),
			"Capabilities": v(caps), "Device": v(dbus.ObjectPath(testDev))}}
	}
	return o
}

func TestDeviceInfo(t *testing.T) {
	info, ok := deviceInfo(testObjects([]byte{0x3f, 0xff, 0x02, 0x35}), "00:11:22:aa:bb:cc")
	if !ok {
		t.Fatal("device not found")
	}
	if info.Name != "SoundCore 2" || info.Alias != "Kitchen" {
		t.Errorf("names: %q %q", info.Name, info.Alias)
	}
	if len(info.caps) != 1 || !info.caps[0].dual() {
		t.Errorf("caps: %+v", info.caps)
	}
	if info.transport != "active" {
		t.Errorf("transport state %q", info.transport)
	}
	if !info.confOK || info.conf.kbps() != 452 {
		t.Errorf("configuration: ok %v, %d kbit/s", info.confOK, info.conf.kbps())
	}
}

func TestDeviceInfoWithoutDualChannel(t *testing.T) {
	info, _ := deviceInfo(testObjects([]byte{0x31, 0xff, 0x02, 0x35}), "00:11:22:AA:BB:CC")
	if len(info.caps) != 1 || info.caps[0].dual() {
		t.Errorf("caps: %+v", info.caps)
	}
}

func TestDeviceInfoWithoutRemoteEndpoints(t *testing.T) {
	info, ok := deviceInfo(testObjects(nil), "00:11:22:AA:BB:CC")
	if !ok || len(info.caps) != 0 {
		t.Errorf("found %v, caps %+v: unknown capabilities expected", ok, info.caps)
	}
	if _, ok := deviceInfo(testObjects(nil), "00:00:00:00:00:00"); ok {
		t.Error("unknown address found")
	}
}

func TestDroppedByPhone(t *testing.T) {
	sig := func(path, reason string) *dbus.Signal {
		return &dbus.Signal{Path: dbus.ObjectPath(path), Name: "org.bluez.Device1.Disconnected", Body: []interface{}{reason, "text"}}
	}
	if a, ok := droppedByPhone(sig(testDev, "org.bluez.Reason.Local")); !ok || a != soundcore {
		t.Errorf("%q %v", a, ok)
	}
	for _, s := range []*dbus.Signal{nil, sig(testDev, "org.bluez.Reason.Remote"), sig(testDev, "org.bluez.Reason.Timeout"),
		sig("/org/bluez/hci0", "org.bluez.Reason.Local"), {Path: testDev, Name: "org.bluez.Device1.Disconnected"}} {
		if _, ok := droppedByPhone(s); ok {
			t.Errorf("%+v", s)
		}
	}
	b := systemBluez{drops: map[string]time.Time{soundcore: time.Unix(1000, 0)}}
	if !b.dropped(soundcore, time.Unix(999, 0)) || b.dropped(soundcore, time.Unix(1001, 0)) || b.dropped(earbuds, time.Time{}) {
		t.Error("only this device, and only since then")
	}
}
