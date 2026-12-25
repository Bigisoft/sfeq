package main

// Bluetooth devices that accept a codec mode but cannot play it. No stack
// can detect bad decoding (the speaker plays noise and reports nothing), so
// such devices are listed in a data file, never in the code: the shipped
// /usr/share/sfeq/bt-quirks.conf plus the user's own
// ~/.config/sfeq/bt-quirks.conf. Both are read at every check, so an edit
// applies at the next connect. A missing or unreadable file is an empty
// list.
//
// One device per line, comments start with #:
//
//	name   <the device's own name (BlueZ Device1.Name), any case>  no <feature>
//	prefix <the first bytes of its Bluetooth address>              no <feature>
//
// Features: sbc-xq (the device cannot play SBC XQ).

import (
	"os"
	"path/filepath"
	"strings"
)

type btQuirk struct{ kind, value, feature string }

var quirkPaths = []string{"/usr/share/sfeq/bt-quirks.conf", filepath.Join(dir, "bt-quirks.conf")}

func parseQuirks(text string) []btQuirk {
	var qs []btQuirk
	for _, l := range strings.Split(text, "\n") {
		f := strings.Fields(stripComment(l))
		if len(f) < 4 || f[len(f)-2] != "no" {
			continue
		}
		if f[0] != "name" && f[0] != "prefix" {
			continue
		}
		qs = append(qs, btQuirk{f[0], strings.Join(f[1:len(f)-2], " "), f[len(f)-1]})
	}
	return qs
}

// stripComment cuts a # comment: at the start of the line or after a space
// (so a name may still contain #).
func stripComment(l string) string {
	for i := 0; i < len(l); i++ {
		if l[i] == '#' && (i == 0 || l[i-1] == ' ' || l[i-1] == '\t') {
			return l[:i]
		}
	}
	return l
}

func loadQuirks(paths ...string) []btQuirk {
	var qs []btQuirk
	for _, p := range paths {
		if b, err := os.ReadFile(p); err == nil {
			qs = append(qs, parseQuirks(string(b))...)
		}
	}
	return qs
}

func normBtAddr(a string) string {
	return strings.ToUpper(strings.NewReplacer("-", ":", "_", ":").Replace(strings.TrimSpace(a)))
}

// quirkNo: the device with this name and address cannot do feature.
func quirkNo(qs []btQuirk, feature, name, addr string) bool {
	name = strings.Join(strings.Fields(name), " ")
	addr = normBtAddr(addr)
	for _, q := range qs {
		if q.feature != feature {
			continue
		}
		switch q.kind {
		case "name":
			if name != "" && strings.EqualFold(q.value, name) {
				return true
			}
		case "prefix":
			if p := normBtAddr(q.value); addr != "" && p != "" && strings.HasPrefix(addr, p) {
				return true
			}
		}
	}
	return false
}
