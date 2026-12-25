package forget

import (
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
)

const tempName = ".sfeq-forget.tmp"

// hook lets a test change the file between reading and replacing it.
var hook func()

// Storage is BlueZ's storage; UID owns everything in it (root).
type Storage struct {
	Dir string
	UID uint32
}

// openAt opens a name in a directory without following links.
func openAt(dir int, name string, flags int, mode uint32) (*os.File, error) {
	fd, err := syscall.Openat(dir, name, flags|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK, mode)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

func stat(f *os.File) (syscall.Stat_t, error) {
	var st syscall.Stat_t
	err := syscall.Fstat(int(f.Fd()), &st)
	return st, err
}

// openDir opens a directory that only its owner can change.
func (s Storage) openDir(at int, name string) (*os.File, error) {
	d, err := openAt(at, name, syscall.O_RDONLY|syscall.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	st, err := stat(d)
	if err == nil && (st.Uid != s.UID || st.Mode&0022 != 0) {
		err = errors.New("others can change this folder")
	}
	if err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

func (s Storage) openCache(dir int, name string) (*os.File, syscall.Stat_t, error) {
	f, err := openAt(dir, name, syscall.O_RDONLY, 0)
	if err != nil {
		return nil, syscall.Stat_t{}, err
	}
	st, err := stat(f)
	if err == nil && (st.Mode&syscall.S_IFMT != syscall.S_IFREG || st.Nlink != 1 || st.Uid != s.UID || st.Mode&0002 != 0) {
		err = errors.New("not a plain file of its owner")
	}
	if err != nil {
		f.Close()
		return nil, st, err
	}
	return f, st, nil
}

// Forget removes the last used format of a device. off is asked right
// before the change: the device must still be disconnected.
func (s Storage) Forget(adapter, device string, off func() bool) (string, error) {
	if !reAddr.MatchString(adapter) || !reAddr.MatchString(device) {
		return Refused, errors.New("not a Bluetooth address")
	}
	dirs := make([]*os.File, 0, 3)
	defer func() {
		for _, d := range dirs {
			d.Close()
		}
	}()
	at := -100 // AT_FDCWD
	for i, name := range []string{s.Dir, adapter, "cache"} {
		d, err := s.openDir(at, name)
		if err != nil {
			return Refused, fmt.Errorf("folder %d: %w", i, plain(err))
		}
		dirs = append(dirs, d)
		at = int(d.Fd())
	}
	f, was, err := s.openCache(at, device)
	if err != nil {
		return Refused, fmt.Errorf("cache file: %w", plain(err))
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxCacheFile+1))
	if err != nil {
		return Refused, plain(err)
	}
	out, found, err := dropLastUsed(b)
	if err != nil {
		return Refused, err
	}
	if !found {
		return Done, nil
	}
	_ = syscall.Unlinkat(at, tempName) // of a run that was cut short
	tmp, err := openAt(at, tempName, syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL, 0600)
	if err != nil {
		return Refused, plain(err)
	}
	defer tmp.Close()
	keep := false
	defer func() {
		if !keep {
			_ = syscall.Unlinkat(at, tempName)
		}
	}()
	if err := writeLike(tmp, out, was); err != nil {
		return Refused, plain(err)
	}
	if hook != nil {
		hook()
	}
	// BlueZ may have connected the device or written the file meanwhile;
	// asking takes time, so the file comes last
	if !off() {
		return Later, nil
	}
	g, now, err := s.openCache(at, device)
	if err != nil {
		return Later, nil
	}
	g.Close()
	if now.Ino != was.Ino || now.Dev != was.Dev || now.Size != was.Size || now.Mtim != was.Mtim || now.Ctim != was.Ctim {
		return Later, nil
	}
	if err := syscall.Renameat(at, tempName, at, device); err != nil {
		return Refused, plain(err)
	}
	keep = true
	_ = syscall.Fsync(at)
	return Done, nil
}

// writeLike fills the new file and gives it the owner and mode of the old.
func writeLike(f *os.File, b []byte, was syscall.Stat_t) error {
	if _, err := f.Write(b); err != nil {
		return err
	}
	st, err := stat(f)
	if err != nil {
		return err
	}
	if st.Uid != was.Uid || st.Gid != was.Gid {
		if err := f.Chown(int(was.Uid), int(was.Gid)); err != nil {
			return err
		}
	}
	if err := syscall.Fchmod(int(f.Fd()), was.Mode&07777); err != nil {
		return err
	}
	return f.Sync()
}

// plain keeps names, which hold addresses, out of the log.
func plain(err error) error {
	var p *os.PathError
	if errors.As(err, &p) {
		return p.Err
	}
	return err
}
