//go:build linux && (amd64 || arm64)

package source

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func TestPrivateBlockRead(t *testing.T) {
	d := os.Getenv("DRE_TEST_DISK")
	if d == "" {
		t.Skip("private synthetic loop required")
	}
	if os.Getuid() == 0 || !strings.HasPrefix(d, "/dev/shm/dre-read-") {
		t.Fatal("requires unprivileged private fixture")
	}
	truth, e := os.Open(d + "/whole")
	if e != nil {
		t.Fatal(e)
	}
	defer truth.Close()
	origins := make([]c.Origin, 2)
	for i, p := range []string{"/disk", "/part"} {
		o, e := BlockMetadata(d + p)
		if e != nil || !strings.HasPrefix(o.Block.Disk, "7:") || o.Block.Capacity != 32<<20 || !o.Block.ReadOnly {
			t.Fatal("wrong loop", e)
		}
		origins[i] = o
	}
	for i, o := range origins {
		h, e := Open(o)
		if e != nil {
			t.Fatal(e)
		}
		defer h.Close()
		if flags, _, errno := syscall.Syscall(syscall.SYS_FCNTL, h.f.Fd(), syscall.F_GETFL, 0); errno != 0 || flags&syscall.O_ACCMODE != syscall.O_RDONLY {
			t.Fatal("not read-only")
		}
		for _, other := range origins {
			f, e := Open(other)
			if e == nil {
				f.Close()
				t.Fatal("conflicting open allowed")
			}
			if !errors.Is(e, syscall.EBUSY) {
				t.Fatal("wrong busy reason", e)
			}
		}
		for _, r := range [][2]int64{{0, 1}, {511, 17}, {4092, 27}, {o.Size - 17, 17}, {o.Size, 0}} {
			offset, length := r[0], r[1]
			got, want := make([]byte, length), make([]byte, length)
			n, e := h.ReadAt(got, offset)
			n2, e2 := truth.ReadAt(want, offset+o.Block.Start)
			if int64(n) != length || n2 != n || e != nil || e2 != nil || !bytes.Equal(got, want) {
				t.Fatalf("range %d %d", offset, length)
			}
		}
		for _, off := range []int64{-1, o.Size - 1, o.Size, 1 << 62} {
			b := []byte{17, 19}
			if n, e := h.ReadAt(b, off); n != 0 || !errors.Is(e, c.ErrRange) || b[0] != 17 || b[1] != 19 {
				t.Fatal("range escaped")
			}
		}
		digest := func(r io.ReaderAt, start int64) string {
			sum := sha256.New()
			if n, e := io.Copy(sum, io.NewSectionReader(r, start, o.Size)); e != nil || n != o.Size {
				t.Fatal(n, e)
			}
			return fmt.Sprintf("%x", sum.Sum(nil))
		}
		if digest(h, 0) != digest(truth, o.Block.Start) {
			t.Fatal("device bytes differ")
		}
		if e = h.Check(); e != nil {
			t.Fatal(e)
		}
		if e = h.Close(); e != nil {
			t.Fatal(e)
		}
		if h.Check() == nil {
			t.Fatal("closed file")
		}
		bad := o
		bad.Block.Sequence++
		if f, e := Open(bad); e == nil {
			f.Close()
			t.Fatal("accepted stale disk sequence")
		}
		another, e := Open(o)
		if e != nil {
			t.Fatal(e)
		}
		another.id.Block.Session = "replaced"
		if !errors.Is(another.Check(), c.ErrIdentity) {
			t.Fatal("accepted changed backing")
		}
		another.Close()
		if i == 0 && o.Block.Start != 0 || i == 1 && o.Block.Start != 1<<20 {
			t.Fatal("wrong range")
		}
	}
	fmt.Println("OS01b kernel", origins[0].Block.Logical, "whole partition 50331648 bytes, 4 conflicts, 8 denied reads")
}
