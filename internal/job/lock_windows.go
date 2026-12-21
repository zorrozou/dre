package job

import (
	"os"
	"syscall"
	"unsafe"
)

// Lock a single byte with LOCKFILE_EXCLUSIVE_LOCK and LOCKFILE_FAIL_IMMEDIATELY.
// The kernel releases it if the process exits without closing its file.
func lockFile(f *os.File) error {
	var ov syscall.Overlapped
	ok, _, err := syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx").Call(f.Fd(), 3, 0, 1, 0, uintptr(unsafe.Pointer(&ov)))
	if ok == 0 {
		return err
	}
	return nil
}
