package main

// The battery of the connected Bluetooth devices, as far as BlueZ knows it:
// org.bluez.Battery1 on the device or below it, whoever provides it. It comes
// some time after the connection, and may go again. There is one for most
// devices, but there can be several. Without one nothing is shown, never an
// old value.

import (
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

// batteryLevel is one battery of a device. Part says which one ("left",
// "right", "case"), "" when that is not known: BlueZ does not tell.
type batteryLevel struct {
	Part  string `json:"part,omitempty"`
	Level int    `json:"level"` // %
}

var batteries struct {
	sync.Mutex
	m map[string][]batteryLevel // by address
}

func batteryLevels() map[string][]batteryLevel {
	batteries.Lock()
	defer batteries.Unlock()
	return batteries.m // replaced, never changed
}

// readBatteries finds the batteries in GetManagedObjects' answer.
func readBatteries(objs map[dbus.ObjectPath]map[string]map[string]dbus.Variant) map[string][]batteryLevel {
	res := map[string][]batteryLevel{}
	paths := slices.Sorted(maps.Keys(objs)) // always in the same order
	for _, dev := range paths {
		d, ok := objs[dev]["org.bluez.Device1"]
		if !ok {
			continue
		}
		if on, _ := d["Connected"].Value().(bool); !on {
			continue
		}
		addr := normBtAddr(variantString(d["Address"]))
		for _, p := range paths {
			b, ok := objs[p]["org.bluez.Battery1"]
			if !ok || p != dev && !strings.HasPrefix(string(p), string(dev)+"/") {
				continue
			}
			if v, ok := b["Percentage"].Value().(byte); ok && v <= 100 {
				res[addr] = append(res[addr], batteryLevel{Level: int(v)})
			}
		}
	}
	return res
}

// aboutBattery: the signal may change what readBatteries finds.
func aboutBattery(sig *dbus.Signal) bool {
	if sig == nil {
		return false
	}
	switch sig.Name {
	case "org.freedesktop.DBus.NameOwnerChanged": // BlueZ stopped or started
		return true
	case "org.freedesktop.DBus.ObjectManager.InterfacesAdded":
		if len(sig.Body) > 1 {
			ifs, _ := sig.Body[1].(map[string]map[string]dbus.Variant)
			_, ok := ifs["org.bluez.Battery1"]
			return ok
		}
	case "org.freedesktop.DBus.ObjectManager.InterfacesRemoved":
		if len(sig.Body) > 1 {
			ifs, _ := sig.Body[1].([]string)
			return slices.Contains(ifs, "org.bluez.Battery1")
		}
	case "org.freedesktop.DBus.Properties.PropertiesChanged":
		if len(sig.Body) > 1 {
			props, _ := sig.Body[1].(map[string]dbus.Variant)
			_, on := props["Connected"]
			return sig.Body[0] == "org.bluez.Battery1" || sig.Body[0] == "org.bluez.Device1" && on
		}
	}
	return false
}

// checkBatteries reads them and tells the app about a change.
func checkBatteries() {
	objs, err := liveBluez.objects()
	if err != nil {
		objs = nil // nothing is known
	}
	setBatteries(readBatteries(objs))
}

func setBatteries(m map[string][]batteryLevel) {
	batteries.Lock()
	same := maps.EqualFunc(batteries.m, m, slices.Equal[[]batteryLevel])
	batteries.m = m
	batteries.Unlock()
	if !same {
		outputChanged()
	}
}

// watchBatteries listens on a connection of its own; the system bus outlives
// the service.
func watchBatteries() {
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		return
	}
	defer conn.Close()
	ch := make(chan *dbus.Signal, 64)
	conn.Signal(ch)
	from := dbus.WithMatchSender("org.bluez")
	props := dbus.WithMatchInterface("org.freedesktop.DBus.Properties")
	for _, m := range [][]dbus.MatchOption{
		{from, dbus.WithMatchInterface("org.freedesktop.DBus.ObjectManager")},
		{from, props, dbus.WithMatchArg(0, "org.bluez.Battery1")},
		{from, props, dbus.WithMatchArg(0, "org.bluez.Device1")},
		{dbus.WithMatchSender("org.freedesktop.DBus"), dbus.WithMatchInterface("org.freedesktop.DBus"),
			dbus.WithMatchMember("NameOwnerChanged"), dbus.WithMatchArg(0, "org.bluez")},
	} {
		if err := conn.AddMatchSignal(m...); err != nil {
			return
		}
	}
	checkBatteries()
	soon := time.NewTimer(time.Hour)
	for {
		select {
		case sig, ok := <-ch:
			if !ok {
				setBatteries(nil) // nobody would tell about a change any more
				return
			}
			if aboutBattery(sig) {
				soon.Reset(200 * time.Millisecond) // they come in groups
			}
		case <-soon.C:
			checkBatteries()
		}
	}
}
