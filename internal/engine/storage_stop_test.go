package engine

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"syscall"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func TestStorageCodes(t *testing.T) {
	for _, x := range []struct {
		cause syscall.Errno
		want  string
	}{
		{39, "storage_full"}, {112, "storage_full"}, {223, "file_size_limit"}, {1295, "storage_quota"},
	} {
		e := &os.PathError{Path: "not a status", Op: "write", Err: x.cause}
		if classifyStorage(e, true) != x.want || runtime.GOOS == "linux" && StorageStopCode(e) != "" {
			t.Fatal(x)
		}
	}
	for _, e := range []error{nil, errors.New("ENOSPC"), errors.New("storage_full"), fmt.Errorf("file too large: %w", c.ErrBudget), os.ErrClosed, syscall.EIO} {
		if StorageStopCode(e) != "" {
			t.Fatal(e)
		}
	}
	joined := errors.Join(c.ErrUnsafe, syscall.ENOSPC)
	if a, b := stopReason(joined, false); a != "blocked" || b != "unsafe_object" || StorageStopCode(joined) != "storage_full" {
		t.Fatal(a, b)
	}
}
