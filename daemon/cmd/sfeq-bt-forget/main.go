// sfeq-bt-forget makes BlueZ forget the format that froze a Bluetooth
// device. It runs as root, started by sfeq-bt-forget.path when the
// equalizer service left a request, takes no arguments and reads nothing
// but the names of the requests (see internal/forget). It never touches
// pairing keys and never restarts BlueZ. It also switches Bluetooth HD voice
// on or off for the next start of the sound service (see internal/hdvoice).
package main

import (
	"context"
	"log"
	"os"
	"time"

	"sfeq/internal/forget"
	"sfeq/internal/hdvoice"

	"github.com/godbus/dbus/v5"
)

func main() {
	log.SetFlags(0)
	if len(os.Args) > 1 {
		log.Fatal("takes no arguments")
	}
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		log.Print("no system bus") // every request is answered with "later"
	}
	off := func(adapter, device string) bool {
		if conn == nil {
			return false
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		var objs forget.Objects
		err := conn.Object("org.bluez", "/").CallWithContext(ctx, "org.freedesktop.DBus.ObjectManager.GetManagedObjects",
			dbus.FlagNoAutoStart).Store(&objs)
		return err == nil && forget.Disconnected(objs, adapter, device)
	}
	storage := forget.Storage{Dir: forget.StorageDir, UID: 0}
	err = forget.Serve(forget.RequestDir, forget.ResultDir, func(adapter, device string) (string, error) {
		still := func() bool { return off(adapter, device) }
		if !still() {
			return forget.Later, nil
		}
		return storage.Forget(adapter, device, still)
	}, map[string]func() error{
		hdvoice.On:  func() error { return hdvoice.Set(true, hdvoice.SystemPA, hdvoice.File) },
		hdvoice.Off: func() error { return hdvoice.Set(false, hdvoice.SystemPA, hdvoice.File) },
	}, log.Printf)
	if err != nil {
		log.Fatal("the requests could not be read")
	}
}
