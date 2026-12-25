package forget

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/godbus/dbus/v5"
)

// maxRequests in one run; more are nonsense and are thrown away.
const maxRequests = 32

// Serve answers the requests in dir and takes every one away, also those
// that are none: the path unit starts the helper again while any is left.
func Serve(dir, results string, handle func(adapter, device string) (string, error), logf func(string, ...any)) error {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for i, e := range ents {
		p := filepath.Join(dir, e.Name())
		adapter, device, ok := ParseName(e.Name())
		fi, err := e.Info()
		ok = ok && i < maxRequests && err == nil && fi.Mode().IsRegular() && fi.Size() == 0
		// first of all, so that a request is never answered twice; Remove
		// takes the name itself, never what a link points to
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			logf("a request could not be removed")
			continue
		}
		if !ok {
			logf("ignored something that is not a request")
			continue
		}
		res, err := handle(adapter, device)
		switch {
		case err != nil:
			logf("%s: %v", res, err)
		default:
			logf("last format of a device: %s", map[string]string{Done: "forgotten", Later: "not now, the device is connected or changing"}[res])
		}
		if err := writeResult(results, e.Name(), res); err != nil {
			logf("the answer could not be written")
		}
	}
	return nil
}

func writeResult(dir, name, res string) error {
	tmp := filepath.Join(dir, name+".tmp")
	if err := os.WriteFile(tmp, []byte(res+"\n"), 0644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, name))
}

type Objects = map[dbus.ObjectPath]map[string]map[string]dbus.Variant

// Disconnected: BlueZ has this device paired with this adapter, and it is
// not connected and has no music channel.
func Disconnected(objs Objects, adapter, device string) bool {
	str := func(v dbus.Variant) string { s, _ := v.Value().(string); return s }
	for p, ifs := range objs {
		d, ok := ifs["org.bluez.Device1"]
		if !ok || str(d["Address"]) != device {
			continue
		}
		a, _ := d["Adapter"].Value().(dbus.ObjectPath)
		if str(objs[a]["org.bluez.Adapter1"]["Address"]) != adapter {
			continue
		}
		paired, _ := d["Paired"].Value().(bool)
		connected, known := d["Connected"].Value().(bool)
		if !paired || !known || connected {
			return false
		}
		for t, tifs := range objs {
			if _, ok := tifs["org.bluez.MediaTransport1"]; ok && strings.HasPrefix(string(t), string(p)+"/") {
				return false
			}
		}
		return true
	}
	return false
}
