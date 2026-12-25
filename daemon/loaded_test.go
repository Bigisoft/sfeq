package main

import (
	"testing"
	"time"
)

func TestLoadedVersion(t *testing.T) {
	at := func(s int64) time.Time { return time.Unix(s, 0) }
	const f = "/etc/pulse/xpolicy.conf.d/zz-sfeq-voip.conf"
	for _, c := range []struct {
		name    string
		history string
		inst    fileVersion
		start   time.Time
		want    string
	}{
		{"installed before the sound service started", "", fileVersion{at(100), "new"}, at(200), rulesLoaded},
		{"first install", "0 - " + f + "\n", fileVersion{at(300), "new"}, at(200), rulesMissing},
		{"first install, then an update", "0 - " + f + "\n300 aaa " + f + "\n", fileVersion{at(400), "new"}, at(200), rulesMissing},
		{"update, same content", "100 new " + f + "\n", fileVersion{at(300), "new"}, at(200), rulesLoaded},
		{"update, content changed", "100 old " + f + "\n", fileVersion{at(300), "new"}, at(200), rulesOld},
		{"two updates, the loaded one is the first", "100 new " + f + "\n250 mid " + f + "\n", fileVersion{at(300), "new"}, at(200), rulesLoaded},
		{"the sound service restarted since", "100 old " + f + "\n", fileVersion{at(150), "new"}, at(200), rulesLoaded},
		{"removed, sound service restarted, installed again", "100 new " + f + "\n150 - " + f + "\n", fileVersion{at(300), "new"}, at(200), rulesMissing},
		{"removed and installed again, still loaded", "100 new " + f + "\n250 - " + f + "\n", fileVersion{at(300), "new"}, at(200), rulesLoaded},
		{"no history", "", fileVersion{at(300), "new"}, at(200), rulesUnknown},
		{"history starts too late to tell", "250 mid " + f + "\n", fileVersion{at(300), "new"}, at(200), rulesUnknown},
		{"other files do not count", "100 new /etc/other\n250 mid " + f + "\n", fileVersion{at(300), "new"}, at(200), rulesUnknown},
		{"start of the sound service unknown", "", fileVersion{at(100), "new"}, time.Time{}, rulesUnknown},
	} {
		if got := loadedVersion(f, c.history, c.inst, c.start); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}
