package forget

import (
	"bytes"
	"errors"
	"regexp"
	"unicode/utf8"
)

const maxCacheFile = 1 << 20

var (
	reGroup = regexp.MustCompile(`^\[[^\[\]]+\]$`)
	// two endpoint numbers in hex, as BlueZ writes them
	reLastUsed = regexp.MustCompile(`^LastUsed=[0-9a-f]{2}:[0-9a-f]{2}$`)
)

// dropLastUsed returns the cache file without its LastUsed line; every other
// byte stays. found is false if there is no such line. Anything BlueZ would
// not have written is an error: the file is left alone then.
func dropLastUsed(b []byte) (out []byte, found bool, err error) {
	switch {
	case len(b) == 0:
		return nil, false, errors.New("the file is empty")
	case len(b) > maxCacheFile:
		return nil, false, errors.New("the file is too large")
	case b[len(b)-1] != '\n':
		return nil, false, errors.New("the last line is cut short")
	case bytes.ContainsAny(b, "\x00\r") || !utf8.Valid(b):
		return nil, false, errors.New("the file is not plain text")
	}
	group, endpoints, from, to := "", 0, 0, 0
	for at := 0; at < len(b); {
		end := at + bytes.IndexByte(b[at:], '\n') + 1
		line := b[at : end-1]
		switch {
		case len(line) == 0 || line[0] == '#':
		case line[0] == '[':
			if !reGroup.Match(line) {
				return nil, false, errors.New("a group is not readable")
			}
			group = string(line)
			if group == "[Endpoints]" {
				endpoints++
			}
		case group == "" || bytes.IndexByte(line, '=') < 1 || line[0] == ' ' || line[0] == '\t':
			return nil, false, errors.New("a line is not readable")
		case group == "[Endpoints]" && bytes.HasPrefix(line, []byte("LastUsed")):
			if found || !reLastUsed.Match(line) {
				return nil, false, errors.New("the last format is not readable")
			}
			found, from, to = true, at, end
		}
		at = end
	}
	if endpoints > 1 {
		return nil, false, errors.New("a group is there twice")
	}
	if !found {
		return b, false, nil
	}
	return append(append(make([]byte, 0, len(b)), b[:from]...), b[to:]...), true, nil
}
