package main

import (
	"slices"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func TestBtLinks(t *testing.T) {
	sinkUUIDs := v([]string{"0000111e-0000-1000-8000-00805f9b34fb", "0000110B-0000-1000-8000-00805F9B34FB"})
	o := objs{
		"/org/bluez/hci0": {"org.bluez.Adapter1": {"Powered": v(true)}},
		testDev: {"org.bluez.Device1": {"Address": v("00:11:22:AA:BB:CC"), "Alias": v("Buds"),
			"Connected": v(true), "Adapter": v(dbus.ObjectPath("/org/bluez/hci0")), "UUIDs": sinkUUIDs}},
		// a phone: it sends music, it does not play ours
		"/org/bluez/hci0/dev_00_11_22_AA_BB_DD": {"org.bluez.Device1": {"Address": v("00:11:22:AA:BB:DD"),
			"Connected": v(true), "UUIDs": v([]string{"0000110a-0000-1000-8000-00805f9b34fb"})}},
	}
	one := func() btLink {
		l := btLinks(o)
		if len(l) != 1 {
			t.Fatalf("only devices that play music: %+v", l)
		}
		return l[0]
	}
	if l := one(); !l.connected || l.music || l.name != "Buds" || l.addr != "00:11:22:AA:BB:CC" {
		t.Errorf("connected without a music channel: %+v", l)
	}
	transport := func(conf ...byte) {
		o[testDev+"/sep1/fd0"] = map[string]map[string]dbus.Variant{"org.bluez.MediaTransport1": {
			"Device": v(dbus.ObjectPath(testDev)), "Codec": v(byte(0)),
			"UUID": v("0000110a-0000-1000-8000-00805f9b34fb"), "Configuration": v(conf)}}
	}
	transport(0x21, 0x15, 0x02, 0x35)
	if l := one(); !l.music {
		t.Errorf("with one: %+v", l)
	}
}

func TestNoMusicList(t *testing.T) {
	n, t0 := noMusic{}, time.Unix(1000, 0)
	buds, box := btLink{addr: earbuds, name: "Buds", connected: true}, btLink{addr: soundcore, name: "Box", connected: true, music: true}
	at := func(s int, l ...btLink) []string { return n.look(l, t0.Add(time.Duration(s)*time.Second)) }
	if got := at(0, buds, box); len(got) != 0 {
		t.Errorf("the music channel may take a moment after connecting: %v", got)
	}
	if got := at(12, buds, box); !slices.Equal(got, []string{earbuds}) {
		t.Errorf("connected without a music channel: %v", got)
	}
	buds.music = true
	if got := at(14, buds, box); len(got) != 0 {
		t.Errorf("it is back: %v", got)
	}
	buds.music = false
	if got := at(16, buds, box); len(got) != 0 {
		t.Errorf("counts anew: %v", got)
	}
}
