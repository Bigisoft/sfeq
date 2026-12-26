package main

// Which version of our audio policy files the running sound service has
// read. The policy module reads them once, when the sound service starts,
// and cannot be asked. The package notes, before it replaces them, the
// change time and checksum of the files it replaces (rulesHistory, in /run,
// so gone after a restart); the version that was installed when the sound
// service started is the one it has read.

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	rulesHistory = "/run/sfeq/replaced"
	callRules    = "/etc/pulse/xpolicy.conf.d/zz-sfeq-voip.conf"

	rulesLoaded  = ""        // the installed version is in use
	rulesOld     = "old"     // an older version is in use
	rulesMissing = "missing" // none: installed after the sound service started
	rulesUnknown = "unknown" // cannot be told
)

type fileVersion struct {
	at  time.Time // when it came to be in place
	sum string
}

// loadedVersion compares the installed file with the one that was in place
// at start. History lines: "<change time> <checksum> <path>", with "-" as
// the checksum while there was no such file (before a first install, after a
// removal).
func loadedVersion(path, history string, inst fileVersion, start time.Time) string {
	if start.IsZero() {
		return rulesUnknown
	}
	if !inst.at.After(start) {
		return rulesLoaded
	}
	var read fileVersion
	for _, l := range strings.Split(history, "\n") {
		f := strings.Fields(l)
		if len(f) != 3 || f[2] != path {
			continue
		}
		sec, err := strconv.ParseInt(f[0], 10, 64)
		if err != nil {
			continue
		}
		if at := time.Unix(sec, 0); !at.After(start) && !at.Before(read.at) {
			read = fileVersion{at, f[1]}
		}
	}
	switch {
	case read.sum == inst.sum:
		return rulesLoaded
	case read.sum == "-":
		return rulesMissing
	case read.sum == "":
		return rulesUnknown
	}
	return rulesOld
}

// changedAt is the inode change time, which rpm cannot set back (it does
// set the modification time to the packaged one).
func changedAt(fi os.FileInfo) time.Time {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return time.Unix(int64(st.Ctim.Sec), int64(st.Ctim.Nsec))
	}
	return fi.ModTime()
}

// inodeOf is the number of the file on its disk.
func inodeOf(fi os.FileInfo) (uint64, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return uint64(st.Ino), true
}

func installedVersion(path string) (fileVersion, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return fileVersion{}, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return fileVersion{}, err
	}
	s := sha256.Sum256(b)
	return fileVersion{changedAt(fi), hex.EncodeToString(s[:])}, nil
}

// callRulesState: the app call routing the running sound service uses.
func callRulesState() string {
	v, err := installedVersion(callRules)
	if err != nil { // taken away by the user: nothing to wait for
		return rulesLoaded
	}
	h, _ := os.ReadFile(rulesHistory)
	return loadedVersion(callRules, string(h), v, soundServiceStart())
}
