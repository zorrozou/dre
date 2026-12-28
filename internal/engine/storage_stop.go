package engine

import (
	"errors"
	"runtime"
	"syscall"
)

// StorageStopCode identifies storage errors from their underlying cause,
// without guessing a volume or matching platform-specific messages.
func StorageStopCode(err error) string {
	return classifyStorage(err, runtime.GOOS == "windows")
}

func classifyStorage(err error, windows bool) string {
	// Native Win32 codes are distinct from Go's synthesized POSIX values.
	// See x/sys/windows/zerrors_windows.go in the Go toolchain.
	const (
		handleDiskFull    syscall.Errno = 39
		diskFull          syscall.Errno = 112
		fileTooLarge      syscall.Errno = 223
		diskQuotaExceeded syscall.Errno = 1295
	)
	switch {
	case errors.Is(err, syscall.EDQUOT) || windows && errors.Is(err, diskQuotaExceeded):
		return "storage_quota"
	case errors.Is(err, syscall.EFBIG) || windows && errors.Is(err, fileTooLarge):
		return "file_size_limit"
	case errors.Is(err, syscall.ENOSPC) || windows && (errors.Is(err, diskFull) || errors.Is(err, handleDiskFull)):
		return "storage_full"
	}
	return ""
}
