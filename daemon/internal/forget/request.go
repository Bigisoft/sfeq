// Package forget makes BlueZ forget the format a Bluetooth device played
// last, after that format froze the device or the user chose another one.
//
// BlueZ stores the endpoints of the last stream the phone opened as "LastUsed" in its
// cache file of the device and prefers them whenever the phone connects it.
// It has no call to forget them. The file is read once per connection, when
// the signalling channel comes up (a2dp.c load_remote_seps), what was read is
// freed when the channel goes, and every write loads the file anew and
// changes only its own keys. So removing the line while the device is not
// connected is enough, without a restart of BlueZ.
//
// The file belongs to root, so a small helper started by a fixed systemd
// path unit does it (cmd/sfeq-bt-forget). The equalizer service asks by
// creating an empty file whose name is the request: the two addresses,
// nothing else. The helper never reads anything a user wrote.
package forget

import "regexp"

const (
	RequestDir = "/run/sfeq/forget" // the user's session creates requests
	ResultDir  = "/run/sfeq/forgot" // the helper answers, only root writes
	StorageDir = "/var/lib/bluetooth"
)

// The answers. Later: the device is connected, or BlueZ did not answer.
// Refused: something is not as expected, so nothing was changed.
const (
	Done    = "done"
	Later   = "later"
	Refused = "refused"
)

var (
	reAddr = regexp.MustCompile(`^[0-9A-F]{2}(?::[0-9A-F]{2}){5}$`)
	reName = regexp.MustCompile(`^[0-9A-F]{12}-[0-9A-F]{12}$`)
)

// Name is the file name of a request; false if an address is not one.
func Name(adapter, device string) (string, bool) {
	if !reAddr.MatchString(adapter) || !reAddr.MatchString(device) {
		return "", false
	}
	short := func(a string) string { return a[0:2] + a[3:5] + a[6:8] + a[9:11] + a[12:14] + a[15:17] }
	return short(adapter) + "-" + short(device), true
}

// ParseName reads the addresses from the name of a request.
func ParseName(name string) (adapter, device string, ok bool) {
	if !reName.MatchString(name) {
		return "", "", false
	}
	long := func(a string) string {
		return a[0:2] + ":" + a[2:4] + ":" + a[4:6] + ":" + a[6:8] + ":" + a[8:10] + ":" + a[10:12]
	}
	return long(name[:12]), long(name[13:]), true
}
