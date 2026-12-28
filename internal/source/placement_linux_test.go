package source

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func TestPrivateBlockPlacement(t *testing.T) {
	d := os.Getenv("DRE_TEST_DISK")
	if d == "" {
		t.Skip("private synthetic loop required")
	}
	if os.Getuid() == 0 || !strings.HasPrefix(d, "/dev/shm/dre-read-") {
		t.Fatal("private user mode required")
	}
	if os.Getenv("DRE_TEST_MODE") != "ro" {
		t.Skip("only read-only fixtures are eligible")
	}
	tmp, e := os.MkdirTemp("/dev/shm", "dre-sink-")
	if e != nil {
		t.Fatal(e)
	}
	defer os.RemoveAll(tmp)
	work, out := tmp+"/work", tmp+"/out"
	for _, p := range []string{work, out} {
		if os.Mkdir(p, 0700) != nil {
			t.Fatal(p)
		}
	}
	if os.Symlink(work, tmp+"/link") != nil {
		t.Fatal("link")
	}
	for _, suffix := range []string{"/disk", "/part"} {
		o, e := BlockMetadata(d + suffix)
		if e != nil || !strings.HasPrefix(o.Block.Disk, "7:") {
			t.Fatal(e)
		}
		src := []c.Origin{o}
		a, e := BlockPlacement(src, work, out)
		if e != nil || len(a) != 64 {
			t.Fatal("separate roots", e)
		}
		if b, e := BlockPlacement(src, work, ""); e != nil || b != a {
			t.Fatal("work only", e)
		}
		for _, pair := range [][2]string{
			{d + "/shared", out}, {work, d + "/shared"}, {d + "/alias", out}, {work, d + "/alias"}, {d + "/alias", ""},
			{tmp + "/link", out}, {work, tmp + "/link"}, {work, d + "/whole"}, {"", out},
		} {
			if _, e = BlockPlacement(src, pair[0], pair[1]); !errors.Is(e, c.ErrUnsafe) {
				t.Fatal("wrong placement", e)
			}
		}
		bad := o
		bad.Block.Sequence++
		if _, e = BlockPlacement([]c.Origin{o, bad}, work, out); !errors.Is(e, c.ErrIdentity) {
			t.Fatal("missed member change")
		}
	}
	fmt.Println("OS01c isolation", os.Getenv("DRE_TEST_SECTOR"), "4 separate, 18 unsafe, 2 stale")
}
