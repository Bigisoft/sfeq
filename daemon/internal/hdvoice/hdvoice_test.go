package hdvoice

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sailfish = `load-module module-null-source source_name=source.null rate=48000

### Allow overriding bluez5 module options
.ifexists /etc/pulse/bluez5_discover_custom.pa
 .include /etc/pulse/bluez5_discover_custom.pa
.else
 load-module module-bluez5-discover headset=droid enable_msbc=false
.endif

load-module module-policy-enforcement
`

func TestContent(t *testing.T) {
	has := func(name, pa, line, after string) {
		t.Helper()
		got, ok := Content(pa)
		if !ok || !strings.HasSuffix(got, "\n.nofail\n"+line+"\n"+after) {
			t.Errorf("%s: %v %q", name, ok, got)
		}
	}
	const line = "load-module module-bluez5-discover headset=droid enable_msbc=true"
	has("as it is now", ".nofail\n.include x\n.fail\n"+sailfish, line, ".fail\n")
	has("the start file goes on after errors: so it stays", ".nofail\n"+sailfish, line, "")
	has("other arguments of another version are kept",
		strings.Replace(sailfish, "enable_msbc=false", "enable_msbc=false avrcp_absolute_volume=1", 1), line+" avrcp_absolute_volume=1", ".fail\n")
	for name, change := range map[string][2]string{
		"no way to replace the line":     {".ifexists /etc/pulse/bluez5_discover_custom.pa", ".ifexists /etc/pulse/other.pa"},
		"the option does not exist":      {" enable_msbc=false", ""},
		"it is on already":               {"enable_msbc=false", "enable_msbc=true"},
		"another module":                 {"module-bluez5-discover", "module-bluetooth-discover"},
		"a second line":                  {".else\n", ".else\n load-module module-bluez5-discover enable_msbc=false\n"},
		"something else in the line":     {"headset=droid", "headset=droid; x"},
		"the line is outside the choice": {".else\n load-module", ".else\n.endif\n load-module"},
	} {
		pa := strings.Replace(sailfish, change[0], change[1], 1)
		if pa == sailfish {
			t.Fatal(name, ": nothing changed")
		}
		if got, ok := Content(pa); ok {
			t.Errorf("%s: %q", name, got)
		}
	}
	if _, ok := Content(""); ok {
		t.Error("no start file")
	}
}

func TestSet(t *testing.T) {
	d := t.TempDir()
	pa, file := filepath.Join(d, "default.pa"), filepath.Join(d, "hd.pa")
	there := func() bool { _, err := os.Stat(file); return err == nil }
	put := func(s string) {
		if err := os.WriteFile(pa, []byte(s), 0644); err != nil {
			t.Fatal(err)
		}
	}
	set := func(on bool) {
		t.Helper()
		if err := Set(on, pa, file); err != nil {
			t.Fatal(err)
		}
	}
	set(true)
	if there() {
		t.Error("nothing to go by, but written")
	}
	put(sailfish)
	set(false)
	set(true)
	if !there() {
		t.Fatal("not switched on")
	}
	was, _ := os.Stat(file)
	set(true)
	if now, _ := os.Stat(file); !os.SameFile(was, now) || !now.ModTime().Equal(was.ModTime()) {
		t.Error("written again without a change")
	}
	put(strings.Replace(sailfish, "headset=droid", "headset=auto", 1))
	set(true)
	if b, _ := os.ReadFile(file); !strings.Contains(string(b), "headset=auto") {
		t.Errorf("a system update changed the line: %s", b)
	}
	put("")
	set(true)
	if there() {
		t.Error("the start file is not as expected any more: back to the phone's own line")
	}
	put(sailfish)
	set(true)
	set(false)
	if l, _ := os.ReadDir(d); there() || len(l) != 1 {
		t.Errorf("left behind: %v", l)
	}
}
