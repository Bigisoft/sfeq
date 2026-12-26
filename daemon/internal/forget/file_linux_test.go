package forget

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

const (
	adapter = "99:99:99:99:99:99"
	device  = "00:11:22:AA:BB:EE"
	other   = "00:11:22:AA:BB:CC"
)

func yes() bool { return true }

// storage is a copy of BlueZ's folders with two devices and a pairing key.
func storage(t *testing.T) (Storage, string) {
	d := t.TempDir()
	if err := os.Chmod(d, 0755); err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(d, adapter, "cache")
	for _, p := range []string{cache, filepath.Join(d, adapter, device)} {
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for p, body := range map[string]string{
		filepath.Join(cache, device):               sample,
		filepath.Join(cache, other):                sample,
		filepath.Join(d, adapter, device, "info"):  "[LinkKey]\nKey=00\n",
		filepath.Join(d, adapter, device, "extra"): "x",
	} {
		if err := os.WriteFile(p, []byte(body), 0640); err != nil {
			t.Fatal(err)
		}
	}
	return Storage{Dir: d, UID: uint32(os.Getuid())}, filepath.Join(cache, device)
}

// snapshot is every file with its content and mode.
func snapshot(t *testing.T, dir string) map[string]string {
	m := map[string]string{}
	err := filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		body := ""
		if fi.Mode().IsRegular() {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			body = string(b)
		}
		m[p] = fi.Mode().String() + "\n" + body
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func same(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func TestForgetChangesOneLineOfOneFile(t *testing.T) {
	s, file := storage(t)
	// left by a run that was cut short
	if err := os.WriteFile(filepath.Join(filepath.Dir(file), tempName), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	want := snapshot(t, s.Dir)
	delete(want, filepath.Join(filepath.Dir(file), tempName))
	want[file] = strings.Replace(want[file], "LastUsed=04:01\n", "", 1)
	if res, err := s.Forget(adapter, device, yes); res != Done || err != nil {
		t.Fatalf("%s, %v", res, err)
	}
	if got := snapshot(t, s.Dir); !same(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
	// nothing left to forget: the file is not even written again
	before, _ := os.Stat(file)
	if res, err := s.Forget(adapter, device, yes); res != Done || err != nil {
		t.Fatalf("again: %s, %v", res, err)
	}
	after, _ := os.Stat(file)
	if !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
		t.Error("written although there was nothing to change")
	}
}

func TestForgetLeavesEverythingAlone(t *testing.T) {
	for _, c := range []struct {
		name string
		prep func(t *testing.T, s *Storage, file string)
		off  func(file string) bool
		want string
	}{
		{"the device connected meanwhile", nil, func(string) bool { return false }, Later},
		{"BlueZ replaced the file meanwhile", func(t *testing.T, s *Storage, file string) {
			hook = func() {
				_ = os.WriteFile(file+"x", []byte(sample), 0640)
				_ = os.Rename(file+"x", file)
			}
		}, nil, Later},
		{"an unknown format", func(t *testing.T, s *Storage, file string) {
			_ = os.WriteFile(file, []byte("[Endpoints]\nLastUsed=4\n"), 0640)
		}, nil, Refused},
		{"the file is a link", func(t *testing.T, s *Storage, file string) {
			_ = os.Rename(file, file+"x")
			_ = os.Symlink(file+"x", file)
		}, nil, Refused},
		{"the file has a second name", func(t *testing.T, s *Storage, file string) { _ = os.Link(file, file+"x") }, nil, Refused},
		{"the file is a pipe", func(t *testing.T, s *Storage, file string) {
			_ = os.Remove(file)
			_ = syscall.Mkfifo(file, 0600)
		}, nil, Refused},
		{"the file is gone", func(t *testing.T, s *Storage, file string) { _ = os.Remove(file) }, nil, Refused},
		{"the cache folder is a link", func(t *testing.T, s *Storage, file string) {
			c := filepath.Dir(file)
			_ = os.Rename(c, c+"x")
			_ = os.Symlink(c+"x", c)
		}, nil, Refused},
		{"the adapter folder is a link", func(t *testing.T, s *Storage, file string) {
			a := filepath.Dir(filepath.Dir(file))
			_ = os.Rename(a, a+"x")
			_ = os.Symlink(a+"x", a)
		}, nil, Refused},
		{"others can write the folder", func(t *testing.T, s *Storage, file string) { _ = os.Chmod(filepath.Dir(file), 0777) }, nil, Refused},
		{"others can write the file", func(t *testing.T, s *Storage, file string) { _ = os.Chmod(file, 0666) }, nil, Refused},
		{"another owner", func(t *testing.T, s *Storage, file string) { s.UID++ }, nil, Refused},
	} {
		s, file := storage(t)
		hook = nil
		if c.prep != nil {
			c.prep(t, &s, file)
		}
		meanwhile := hook
		hook = nil
		before := snapshot(t, s.Dir)
		if meanwhile != nil {
			hook = meanwhile
		}
		off := yes
		if c.off != nil {
			off = func() bool { return c.off(file) }
		}
		res, _ := s.Forget(adapter, device, off)
		hook = nil
		if res != c.want {
			t.Errorf("%s: %s, want %s", c.name, res, c.want)
		}
		if after := snapshot(t, s.Dir); !same(before, after) {
			t.Errorf("%s: something was changed:\n%q\n%q", c.name, before, after)
		}
	}
}

func TestForgetTakesAddressesOnly(t *testing.T) {
	s, _ := storage(t)
	for _, bad := range [][2]string{{"..", device}, {adapter, "../" + device + "/info"}, {adapter, ""}, {"", device}, {adapter, strings.ToLower(device)}} {
		if res, err := s.Forget(bad[0], bad[1], yes); res != Refused || err == nil {
			t.Errorf("%v: %s", bad, res)
		}
	}
}

// The helper runs with a tight umask; the session has to read the answer.
func TestAnswersCanBeRead(t *testing.T) {
	old := syscall.Umask(0077)
	defer syscall.Umask(old)
	req, res := t.TempDir(), t.TempDir()
	name, _ := Name(adapter, device)
	if err := os.WriteFile(filepath.Join(req, name), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := Serve(req, res, func(string, string) (string, error) { return Done, nil }, nil, t.Logf); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(res, name))
	if err != nil || fi.Mode().Perm() != 0644 {
		t.Errorf("%v %v", fi, err)
	}
}

// BlueZ may write the file while it is asked about the device.
func TestForgetComparesTheFileLast(t *testing.T) {
	s, file := storage(t)
	newer := sample + "[New]\nA=1\n"
	res, err := s.Forget(adapter, device, func() bool {
		return os.WriteFile(file, []byte(newer), 0640) == nil
	})
	if b, _ := os.ReadFile(file); res != Later || err != nil || string(b) != newer {
		t.Errorf("%s %v: what BlueZ wrote is lost", res, err)
	}
}
