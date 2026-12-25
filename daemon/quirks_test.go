package main

import (
	"os"
	"path/filepath"
	"testing"
)

const testQuirks = `# a comment
   # an indented comment

name    SoundCore 2                no sbc-xq
name  Motorola   DC800  no sbc-xq
prefix  2c:53:d7                   no sbc-xq   # a trailing comment
name    Some Speaker               no something-else
prefix  only two fields
garbage
`

func TestParseQuirks(t *testing.T) {
	qs := parseQuirks(testQuirks)
	if len(qs) != 4 {
		t.Fatalf("want 4 entries (comments and broken lines skipped), got %d: %+v", len(qs), qs)
	}
	if qs[0] != (btQuirk{"name", "SoundCore 2", "sbc-xq"}) || qs[2] != (btQuirk{"prefix", "2c:53:d7", "sbc-xq"}) {
		t.Errorf("entries: %+v", qs)
	}
}

func TestQuirkMatching(t *testing.T) {
	qs := parseQuirks(testQuirks)
	for _, c := range []struct {
		name, addr string
		want       bool
	}{
		{"SoundCore 2", "AA:BB:CC:DD:EE:FF", true},
		{"soundcore 2", "AA:BB:CC:DD:EE:FF", true}, // any case
		{" SoundCore  2 ", "AA:BB:CC:DD:EE:FF", true},
		{"Motorola DC800", "AA:BB:CC:DD:EE:FF", true},   // spaces in the file collapse
		{"SoundCore 2 Pro", "AA:BB:CC:DD:EE:FF", false}, // exact name only
		{"SoundCore", "AA:BB:CC:DD:EE:FF", false},
		{"Hearing aid", "2C:53:D7:01:02:03", true}, // address prefix, any case
		{"Hearing aid", "2c-53-d7-01-02-03", true},
		{"Hearing aid", "2C:53:D8:01:02:03", false},
		{"Some Speaker", "AA:BB:CC:DD:EE:FF", false}, // another feature
		{"", "", false},
	} {
		if got := quirkNo(qs, "sbc-xq", c.name, c.addr); got != c.want {
			t.Errorf("%q %s: %v, want %v", c.name, c.addr, got, c.want)
		}
	}
	if !quirkNo(qs, "something-else", "some speaker", "") {
		t.Error("other feature not matched")
	}
}

func TestLoadQuirksMergesFilesAndSkipsMissingOnes(t *testing.T) {
	d := t.TempDir()
	shipped, user := filepath.Join(d, "shipped.conf"), filepath.Join(d, "user.conf")
	if err := os.WriteFile(shipped, []byte("name SoundCore 2 no sbc-xq\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(user, []byte("# mine\nname My Speaker no sbc-xq\n"), 0644); err != nil {
		t.Fatal(err)
	}
	qs := loadQuirks(filepath.Join(d, "missing.conf"), shipped, user, d /* a directory */)
	if !quirkNo(qs, "sbc-xq", "SoundCore 2", "") || !quirkNo(qs, "sbc-xq", "my speaker", "") {
		t.Errorf("entries of both files expected: %+v", qs)
	}
	if qs := loadQuirks(filepath.Join(d, "missing.conf")); len(qs) != 0 {
		t.Errorf("missing file: want no entries, got %+v", qs)
	}
}

func TestShippedQuirksFileParses(t *testing.T) {
	b, err := os.ReadFile("../config/bt-quirks.conf")
	if err != nil {
		t.Fatal(err)
	}
	qs := parseQuirks(string(b))
	if !quirkNo(qs, "sbc-xq", "SoundCore 2", "AA:BB:CC:DD:EE:FF") {
		t.Errorf("SoundCore 2 not listed: %+v", qs)
	}
	if !quirkNo(qs, "sbc-xq", "x", "2C:53:D7:00:00:00") {
		t.Errorf("Phonak prefix not listed: %+v", qs)
	}
}
