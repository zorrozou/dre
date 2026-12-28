//go:build linux && (amd64 || arm64)

package linux

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	c "github.com/zorrozou/dre/internal/contracts"
)

// These Linux UAPI encodings are shared by amd64 and arm64. Device
// reads on other architectures are disabled until their ABI is verified.
const (
	pathOnly      = 0x200000
	blkROGet      = 0x125e
	blkSSZGet     = 0x1268
	blkGetSize64  = 0x80081272
	blkPBSZGet    = 0x127b
	blkGetDiskSeq = 0x80081280
)

// pin traverses the path without following links. O_PATH takes a reference
// to the node without activating the device. Reopening via that reference
// prevents a replacement name from directing the open at a different disk.
func pin(path string, expected os.FileInfo) (*os.File, error) {
	if path == "/" || !filepath.IsAbs(path) || filepath.Clean(path) != path || expected == nil || expected.Mode().Type() != os.ModeDevice {
		return nil, c.ErrIdentity
	}
	const flags = pathOnly | syscall.O_NOFOLLOW | syscall.O_CLOEXEC
	fd, e := syscall.Open("/", flags|syscall.O_DIRECTORY, 0)
	if e != nil {
		return nil, e
	}
	parts := strings.Split(path[1:], "/")
	for i, name := range parts {
		mode := flags
		if i+1 < len(parts) {
			mode |= syscall.O_DIRECTORY
		}
		next, err := syscall.Openat(fd, name, mode, 0)
		syscall.Close(fd)
		if err != nil {
			return nil, err
		}
		fd = next
	}
	p := os.NewFile(uintptr(fd), path)
	st, e := p.Stat()
	if e != nil || st.Mode().Type() != os.ModeDevice || !os.SameFile(st, expected) {
		p.Close()
		return nil, c.ErrIdentity
	}
	return p, nil
}

func OpenExclusive(path string, expected os.FileInfo) (*os.File, error) {
	p, e := pin(path, expected)
	if e != nil {
		return nil, e
	}
	defer p.Close()
	var fs syscall.Statfs_t
	if syscall.Statfs("/proc/self/fd", &fs) != nil || fs.Type != 0x9fa0 {
		return nil, c.ErrUnsafe
	}
	fd, e := syscall.Open(fmt.Sprintf("/proc/self/fd/%d", p.Fd()), syscall.O_RDONLY|syscall.O_EXCL|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if e != nil {
		return nil, fmt.Errorf("exclusive read-only device open: %w", e)
	}
	f := os.NewFile(uintptr(fd), path)
	cur, e := f.Stat()
	if e != nil || cur.Mode().Type() != os.ModeDevice || !os.SameFile(cur, expected) {
		f.Close()
		return nil, c.ErrIdentity
	}
	return f, nil
}

type readings struct {
	ro, logical, physical uint32
	length, sequence      uint64
}

func (r *readings) read(fd uintptr) error {
	for _, p := range []struct {
		code uintptr
		dest unsafe.Pointer
	}{
		{blkROGet, unsafe.Pointer(&r.ro)},
		{blkSSZGet, unsafe.Pointer(&r.logical)},
		{blkPBSZGet, unsafe.Pointer(&r.physical)},
		{blkGetSize64, unsafe.Pointer(&r.length)},
		{blkGetDiskSeq, unsafe.Pointer(&r.sequence)},
	} {
		_, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, p.code, uintptr(p.dest))
		if e != 0 {
			return fmt.Errorf("%w: block geometry query: %w", c.ErrIdentity, e)
		}
	}
	return nil
}

func (r readings) check(o c.Origin) error {
	b := o.Block
	if r.ro != 1 || !b.ReadOnly || r.sequence == 0 || r.sequence != b.Sequence || o.Size <= 0 || r.length != uint64(o.Size) || int64(r.logical) != b.Logical || int64(r.physical) != b.Physical {
		return fmt.Errorf("%w: device geometry differs from plan", c.ErrIdentity)
	}
	return nil
}

// CheckDescriptor compares the actual open handle, not just the node
// currently visible in sysfs, with the authorized read-only geometry.
func CheckDescriptor(f *os.File, o c.Origin) error {
	conn, e := f.SyscallConn()
	if e != nil {
		return e
	}
	var r readings
	var failure error
	if e = conn.Control(func(fd uintptr) { failure = r.read(fd) }); e != nil {
		return e
	}
	if failure != nil {
		return failure
	}
	return r.check(o)
}
