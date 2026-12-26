package main

import (
	"reflect"
	"strings"
	"testing"

	"github.com/godbus/dbus/v5"
)

func TestReadBatteries(t *testing.T) {
	v := dbus.MakeVariant
	type props = map[string]dbus.Variant
	type ifs = map[string]map[string]dbus.Variant
	dev := func(addr string, on bool) props { return props{"Address": v(addr), "Connected": v(on)} }
	const a, b = "/org/bluez/hci0/dev_00_11_22_AA_BB_CC", "/org/bluez/hci0/dev_00_11_22_DD_EE_FF"
	batt := func(n byte) props { return props{"Percentage": v(n), "Source": v("test")} }
	for _, c := range []struct {
		name string
		objs map[dbus.ObjectPath]map[string]map[string]dbus.Variant
		want map[string][]batteryLevel
	}{
		{"none", map[dbus.ObjectPath]map[string]map[string]dbus.Variant{a: ifs{"org.bluez.Device1": dev(soundcore, true)}}, nil},
		{"one", map[dbus.ObjectPath]map[string]map[string]dbus.Variant{
			a: ifs{"org.bluez.Device1": dev(soundcore, true), "org.bluez.Battery1": batt(100)},
			b: ifs{"org.bluez.Device1": dev(buds2, true)}}, map[string][]batteryLevel{soundcore: {{Level: 100}}}},
		{"several", map[dbus.ObjectPath]map[string]map[string]dbus.Variant{
			a:          ifs{"org.bluez.Device1": dev(soundcore, true)},
			a + "/b2":  ifs{"org.bluez.Battery1": batt(20)},
			a + "/b1":  ifs{"org.bluez.Battery1": batt(0)},
			a + "0/b1": ifs{"org.bluez.Battery1": batt(50)}}, map[string][]batteryLevel{soundcore: {{Level: 0}, {Level: 20}}}},
		{"gone but still listed", map[dbus.ObjectPath]map[string]map[string]dbus.Variant{
			a: ifs{"org.bluez.Device1": dev(soundcore, false), "org.bluez.Battery1": batt(70)}}, nil},
		{"not a percentage", map[dbus.ObjectPath]map[string]map[string]dbus.Variant{
			a: ifs{"org.bluez.Device1": dev(soundcore, true), "org.bluez.Battery1": batt(255)}}, nil},
		{"BlueZ does not answer", nil, nil},
	} {
		got := readBatteries(c.objs)
		if len(got) != len(c.want) || len(got) > 0 && !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestAboutBattery(t *testing.T) {
	v := dbus.MakeVariant
	const props, om = "org.freedesktop.DBus.Properties.PropertiesChanged", "org.freedesktop.DBus.ObjectManager."
	for _, c := range []struct {
		name string
		body []any
		want bool
	}{
		{props, []any{"org.bluez.Battery1", map[string]dbus.Variant{"Percentage": v(byte(20))}, []string{}}, true},
		{props, []any{"org.bluez.Device1", map[string]dbus.Variant{"Connected": v(false)}, []string{}}, true},
		{props, []any{"org.bluez.Device1", map[string]dbus.Variant{"RSSI": v(int16(-40))}, []string{}}, false},
		{om + "InterfacesAdded", []any{dbus.ObjectPath("/x"), map[string]map[string]dbus.Variant{"org.bluez.Battery1": {}}}, true},
		{om + "InterfacesAdded", []any{dbus.ObjectPath("/x"), map[string]map[string]dbus.Variant{"org.bluez.Device1": {}}}, false},
		{om + "InterfacesRemoved", []any{dbus.ObjectPath("/x"), []string{"org.bluez.Battery1"}}, true},
		{om + "InterfacesRemoved", []any{dbus.ObjectPath("/x")}, false},
		{"org.freedesktop.DBus.NameOwnerChanged", nil, true},
	} {
		if got := aboutBattery(&dbus.Signal{Name: c.name, Body: c.body}); got != c.want {
			t.Errorf("%s %v: %v", c.name, c.body, got)
		}
	}
	gone := &dbus.Signal{Name: "org.freedesktop.DBus.NameOwnerChanged", Body: []any{"org.bluez", ":1.5", ""}}
	came := &dbus.Signal{Name: gone.Name, Body: []any{"org.bluez", "", ":1.9"}}
	if !ownerGone(gone) || ownerGone(came) || ownerGone(nil) {
		t.Error("BlueZ stopped or started")
	}
	if aboutBattery(nil) {
		t.Error("nil")
	}
}

func TestBatteryInState(t *testing.T) {
	useTempSettings(t, rock())
	batt := map[string][]batteryLevel{soundcore: {{Level: 80}}}
	if st := outputStates(cur, outs, batt); st[2].Battery != nil {
		t.Error("the battery of a device that is not connected")
	}
	setOutputs(outputs{phone: outSpeaker, active: soundcore, bt: map[string]int{soundcore: 1}}, false)
	st := outputStates(cur, outs, map[string][]batteryLevel{soundcore: {{Level: 80}}, buds2: {{Level: 10}}})
	if len(st) != 3 || !reflect.DeepEqual(st[2].Battery, []batteryLevel{{Level: 80}}) || st[0].Battery != nil {
		t.Errorf("got %+v", st)
	}
	if s := string(mustJSON(t, outputStates(cur, outs, nil))); strings.Contains(s, "battery") {
		t.Errorf("without a value there is no field: %s", s)
	}
}
