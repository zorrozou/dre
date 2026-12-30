package audit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/safefs"
	"github.com/zorrozou/dre/internal/source"
)

func openIssue(e error) string {
	switch {
	case errors.Is(e, os.ErrNotExist):
		return "missing"
	case errors.Is(e, c.ErrUnsafe):
		return "unsafe"
	default:
		return "unreadable"
	}
}

// Re-read no more than the expected logical length. Each regular file
// must still have the same identity, metadata and single name on return.
// A changed or unreadable file is a finding, never a substitute receipt.
func examine(ctx context.Context, dir *os.Root, r c.Receipt, buf, capture []byte) (string, int64, error) {
	if e := ctx.Err(); e != nil {
		return "", 0, e
	}
	if capture != nil && int64(len(capture)) != r.Logical.Length {
		return "", 0, c.ErrRange
	}
	f, e := safefs.OpenRegular(dir, r.File)
	if e != nil {
		return openIssue(e), 0, nil
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		return "unreadable", 0, nil
	}
	if !singleLink(f, info) {
		return "unsafe", 0, nil
	}
	if info.Size() != r.Logical.Length {
		return "different_size", 0, nil
	}
	h := sha256.New()
	var n int64
	for n < info.Size() {
		if e := ctx.Err(); e != nil {
			return "", n, e
		}
		size, err := f.Read(buf[:min(int64(len(buf)), info.Size()-n)])
		if size > 0 {
			h.Write(buf[:size])
			if capture != nil {
				copy(capture[n:], buf[:size])
			}
			n += int64(size)
		}
		if err != nil || size == 0 {
			if errors.Is(err, io.EOF) {
				if n == info.Size() {
					break
				}
				return "changed", n, nil
			}
			return "unreadable", n, nil
		}
	}
	if e := ctx.Err(); e != nil {
		return "", n, e
	}
	end, e := f.Stat()
	if e != nil {
		return "unreadable", n, nil
	}
	here, e := dir.Lstat(r.File)
	if e != nil || !source.Unchanged(info, end) || !source.Unchanged(info, here) || !singleLink(f, end) {
		return "changed", n, nil
	}
	if hex.EncodeToString(h.Sum(nil)) != r.SHA256 {
		return "different_content", n, nil
	}
	return "matched", n, nil
}
