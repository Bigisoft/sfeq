package forget

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

// maxRequests answered in one run, the rest is only taken away; there are
// never so many in real use.
const maxRequests = 32

// oldAnswer: nobody waits for it any more.
const oldAnswer = 10 * time.Minute

// Serve answers the requests in dir and takes every one away, also those
// that are none. It looks again until nothing new is there, because the path
// unit may miss what comes while the helper runs. Only a folder with
// something in it stays: the helper has no rights over what is inside.
// others are requests with a fixed name, which get no answer.
func Serve(dir, results string, handle func(adapter, device string) (string, error), others map[string]func() error, logf func(string, ...any)) error {
	tidy(results)
	junk, stuck := 0, map[string]bool{}
	defer func() {
		if junk > 0 {
			logf("ignored %d things that are not requests", junk)
		}
	}()
	for n := 0; ; {
		ents, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		fresh := false
		for _, e := range ents {
			if stuck[e.Name()] {
				continue
			}
			fresh = true
			adapter, device, ok := ParseName(e.Name())
			fi, err := e.Info()
			other := others[e.Name()]
			ok = (ok || other != nil) && err == nil && fi.Mode().IsRegular() && fi.Size() == 0
			// first of all, so that a request is never answered twice; Remove
			// takes the name itself, never what a link points to
			if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
				stuck[e.Name()], ok = true, false
			}
			if ok {
				n++
			}
			if !ok || n > maxRequests {
				junk++
				continue
			}
			if other != nil {
				if err := other(); err != nil {
					logf("%s: %v", e.Name(), err)
				} else {
					logf("%s: done", e.Name())
				}
				continue
			}
			res, err := handle(adapter, device)
			if err != nil {
				logf("%s: %v", res, err)
			} else {
				logf("last format of a device: %s", map[string]string{Done: "forgotten", Later: "not now, the device is connected or changing"}[res])
			}
			if err := writeResult(results, e.Name(), res); err != nil {
				logf("the answer could not be written")
			}
		}
		if !fresh {
			return nil
		}
	}
}

func tidy(results string) {
	ents, _ := os.ReadDir(results)
	for _, e := range ents {
		if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > oldAnswer {
			_ = os.Remove(filepath.Join(results, e.Name()))
		}
	}
}

// writeResult: the folder says who may read the answers, whatever the umask.
func writeResult(dir, name, res string) error {
	tmp := filepath.Join(dir, name+".tmp")
	if err := os.WriteFile(tmp, []byte(res+"\n"), 0600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0644); err != nil {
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
