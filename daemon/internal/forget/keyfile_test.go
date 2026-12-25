package forget

import (
	"strings"
	"testing"
)

// a cache file as BlueZ 5.88 writes it (made-up device)
const sample = `[General]
Name=Some = Buds [x]

[ServiceRecords]
0x00010001=3601920900000A000100010900013503191108

[Endpoints]
01=00:00:01:ffff0235
02=00:02:01:80ff8c800000
LastUsed=04:01

[NameResolving]
FailedTime=123
`

func TestDropLastUsedTakesOneLineOnly(t *testing.T) {
	want := strings.Replace(sample, "LastUsed=04:01\n", "", 1)
	out, found, err := dropLastUsed([]byte(sample))
	if err != nil || !found || string(out) != want {
		t.Fatalf("found %v, %v:\n%s", found, err, out)
	}
	// again: nothing left to do
	out, found, err = dropLastUsed(out)
	if err != nil || found || string(out) != want {
		t.Errorf("second time: found %v, %v", found, err)
	}
	// the line first, last and alone in its group
	for _, in := range []string{"[Endpoints]\nLastUsed=01:0a\n01=00:00:00:ff\n", "[Endpoints]\n01=00:00:00:ff\nLastUsed=01:0a\n", "[Endpoints]\nLastUsed=01:0a\n"} {
		out, found, err := dropLastUsed([]byte(in))
		if err != nil || !found || string(out) != strings.Replace(in, "LastUsed=01:0a\n", "", 1) {
			t.Errorf("%q: %q, %v, %v", in, out, found, err)
		}
	}
}

func TestDropLastUsedOnlyInItsGroup(t *testing.T) {
	in := "[General]\nLastUsed=04:01\nName=x\n\n[Endpoints]\n01=00:00:01:ff\n"
	if out, found, err := dropLastUsed([]byte(in)); err != nil || found || string(out) != in {
		t.Errorf("another group's key: %q, %v, %v", out, found, err)
	}
}

func TestDropLastUsedRefusesWhatItDoesNotKnow(t *testing.T) {
	for name, in := range map[string]string{
		"empty":                 "",
		"cut short":             "[Endpoints]\nLastUsed=04:01",
		"dos line ends":         "[Endpoints]\r\nLastUsed=04:01\r\n",
		"a zero byte":           "[Endpoints]\nLastUsed=04:01\n\x00\n",
		"not text":              "[Endpoints]\nLastUsed=04:01\n01=\xff\xfe\n",
		"another value":         "[Endpoints]\nLastUsed=04:01:02\n",
		"no value":              "[Endpoints]\nLastUsed=\n",
		"spaces":                "[Endpoints]\nLastUsed = 04:01\n",
		"a similar key":         "[Endpoints]\nLastUsedBearer=le\n",
		"twice":                 "[Endpoints]\nLastUsed=04:01\nLastUsed=04:02\n",
		"the group twice":       "[Endpoints]\nLastUsed=04:01\n[Endpoints]\n01=00\n",
		"a line without a key":  "[Endpoints]\nLastUsed=04:01\nnonsense\n",
		"a key without a group": "a=b\n[Endpoints]\nLastUsed=04:01\n",
		"a broken group":        "[Endpoints]\nLastUsed=04:01\n[Gen\n",
		"an indented line":      "[Endpoints]\n LastUsed=04:01\n",
		"too large":             "[Endpoints]\nLastUsed=04:01\n#" + strings.Repeat("x", maxCacheFile) + "\n",
	} {
		if out, found, err := dropLastUsed([]byte(in)); err == nil || found || out != nil {
			t.Errorf("%s: accepted (found %v)", name, found)
		}
	}
}

func TestRequestNames(t *testing.T) {
	n, ok := Name("99:99:99:99:99:0F", "00:11:22:AA:BB:EE")
	if !ok || n != "99999999990F-001122AABBEE" {
		t.Fatalf("%q %v", n, ok)
	}
	if a, d, ok := ParseName(n); !ok || a != "99:99:99:99:99:0F" || d != "00:11:22:AA:BB:EE" {
		t.Errorf("%q %q %v", a, d, ok)
	}
	for _, bad := range []string{"", "../x", "99999999990F-001122AABBEE\n", "99999999990f-001122aabbee", "99999999990F-001122AABBEE.tmp",
		"99999999990F/001122AABBEE", "99999999990F", "99999999990F-001122AABBEG"} {
		if _, _, ok := ParseName(bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
	for _, bad := range [][2]string{{"", "00:11:22:AA:BB:EE"}, {"99:99:99:99:99:99", "../../etc"}, {"99:99:99:99:99:99", "00:11:22:aa:bb:ee"}} {
		if _, ok := Name(bad[0], bad[1]); ok {
			t.Errorf("%v accepted", bad)
		}
	}
}
