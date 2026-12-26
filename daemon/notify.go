package main

// The notification after a device's first switch to SBC XQ: some devices
// accept SBC XQ but play it as noise, and nothing can detect that, so the
// user is asked once per device. Tapping it calls SetBtDeviceCodec(addr,
// "sbc") on this service through a Sailfish remote action: the hint
// x-nemo-remote-action-default holds "service path interface method"
// followed by each argument as a base64 QDataStream QVariant (the same
// format the update check uses for its tap action).

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"log"
	"maps"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/godbus/dbus/v5"
)

// qvariantString is a QVariant holding a QString as QDataStream (Qt 5)
// writes it: type 10, not null, byte length, UTF-16 big endian.
func qvariantString(s string) []byte {
	u := utf16.Encode([]rune(s))
	b := binary.BigEndian.AppendUint32(nil, 10)
	b = append(b, 0)
	b = binary.BigEndian.AppendUint32(b, uint32(2*len(u)))
	for _, c := range u {
		b = binary.BigEndian.AppendUint16(b, c)
	}
	return b
}

func remoteAction(service, path, iface, method string, args ...string) string {
	f := []string{service, path, iface, method}
	for _, a := range args {
		f = append(f, base64.StdEncoding.EncodeToString(qvariantString(a)))
	}
	return strings.Join(f, " ")
}

func notifyXQ(addr, name string) error {
	if name == "" {
		name = "your Bluetooth device"
	}
	return notify("High quality on "+name, "Sounds wrong? Tap to use Standard for this speaker.",
		remoteAction("org.sfeq", "/org/sfeq", "org.sfeq", "SetBtDeviceCodec", addr, "sbc"))
}

// levelName is what the app calls a level.
func levelName(level string) string {
	switch level {
	case "sbc_xq_552":
		return "Highest"
	case "sbc_xq_453":
		return "High"
	}
	return "Standard"
}

// notifyFailed tells that a level did not work on a device; it goes back
// to another one.
func notifyFailed(name, back string) error {
	if name == "" {
		name = "Your Bluetooth device"
	}
	return notify(name+" is back to "+levelName(back)+" quality",
		"The higher quality did not work on it. If it stays silent or does not connect, put the headphones in their case and take them out again (or switch the speaker off and on).", "")
}

// notifyNoMusic tells that a device stays without music after a level
// failed. A device that connects by itself starts at Standard; pairing it
// again is only needed if the case does not help.
func notifyNoMusic(name string) error {
	if name == "" {
		name = "Your Bluetooth device"
	}
	return notifyRestart("No music on "+name,
		"Put the headphones in their case, take them out and let them connect by themselves (or switch the speaker off and on). If that does not help, restart the sound: the music stops for a few seconds. As the last resort, remove the device in the Bluetooth settings and pair it again.")
}

// notifyStuck tells that no sound can go to a device because the sound
// service gets nothing through to BlueZ any more: the device is fine.
func notifyStuck(name string) error {
	if name == "" {
		name = "Your Bluetooth device"
	}
	return notifyRestart("No music on "+name,
		"The phone's sound system cannot reach Bluetooth devices any more. The device is fine. Restart the sound to get it back: the music stops for a few seconds.")
}

// notifyAdvice: soon it may not reach them any more.
func notifyAdvice() error {
	return notifyRestart("Restart the sound when it suits you",
		"The phone's sound system has run for long. Bluetooth headphones may soon connect without sound. Restarting the sound prevents that: the music stops for a few seconds.")
}

// notifyRestart shows a notification with the button "Restart sound". A tap
// on the notification itself does nothing. There is one at a time.
func notifyRestart(summary, body string) error {
	id, err := showNotification(soundCalls.note(), summary, body, "restart", "Restart sound",
		remoteAction("org.sfeq", "/org/sfeq", "org.sfeq", "RestartSound", "notification"))
	if err == nil {
		soundCalls.setNote(id)
	}
	return err
}

func closeNotification(id uint32) {
	if busConn == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := busConn.Object("org.freedesktop.Notifications", "/org/freedesktop/Notifications").CallWithContext(ctx,
		"org.freedesktop.Notifications.CloseNotification", 0, id).Err; err != nil {
		log.Printf("notification: %v", err)
	}
}

// notify shows a notification; action runs when it is tapped, "" for none.
func notify(summary, body, action string) error {
	_, err := showNotification(0, summary, body, "default", "", action)
	return err
}

func notificationAction(name, label, action string) ([]string, map[string]dbus.Variant) {
	if action == "" {
		return nil, nil
	}
	return []string{name, label}, map[string]dbus.Variant{"x-nemo-remote-action-" + name: dbus.MakeVariant(action)}
}

// showNotification shows one with an action: "default" is a tap on it, any
// other name a button with that label. It takes the place of old, 0: of none.
func showNotification(old uint32, summary, body, name, label, action string) (id uint32, err error) {
	if busConn == nil {
		return 0, errors.New("no session bus")
	}
	hints := map[string]dbus.Variant{
		"urgency":                dbus.MakeVariant(byte(1)),
		"x-nemo-preview-summary": dbus.MakeVariant(summary),
		"x-nemo-preview-body":    dbus.MakeVariant(body),
	}
	actions, more := notificationAction(name, label, action)
	maps.Copy(hints, more)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err = busConn.Object("org.freedesktop.Notifications", "/org/freedesktop/Notifications").CallWithContext(ctx,
		"org.freedesktop.Notifications.Notify", 0, "Equalizer", old, "icon-lock-information",
		summary, body, actions, hints, int32(-1)).Store(&id)
	return id, err
}
