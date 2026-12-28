package source

import (
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func TestPrivateBlockMetadata(t *testing.T) {
	d := os.Getenv("DRE_TEST_DISK")
	if d == "" {
		t.Skip("private synthetic loop required")
	}
	if os.Getuid() == 0 || !strings.HasPrefix(d, "/dev/shm/dre-read-") {
		t.Fatal("requires unprivileged private test fixture")
	}
	sector, e := strconv.ParseInt(os.Getenv("DRE_TEST_SECTOR"), 10, 64)
	if e != nil || sector != 512 && sector != 4096 {
		t.Fatal("sector")
	}
	for _, other := range []string{d + "/whole", d + "/link", d, "/dev/null", d + "/../disk"} {
		if _, e := BlockMetadata(other); e == nil {
			t.Fatal("accepted non-block or indirect path")
		}
	}
	file, e := Metadata(d + "/whole")
	j, e2 := json.Marshal(file)
	if e != nil || e2 != nil || strings.Contains(string(j), `"block"`) {
		t.Fatal("changed ordinary image")
	}
	var base c.BlockIdentity
	for _, part := range []bool{false, true} {
		name, n, start := "/disk", int64(32<<20), int64(0)
		if part {
			name, n, start = "/part", 16<<20, 1<<20
		}
		p := d + name
		st, e := os.Stat(p)
		if e != nil || st.Mode().Perm() != 0 {
			t.Fatal("unexpected test permissions")
		}
		if _, e := Metadata(p); e == nil {
			t.Fatal("image API admitted a device")
		}
		o, e := BlockMetadata(p)
		if e == nil {
			h, err := Open(o)
			if err == nil {
				h.Close()
				t.Fatal("read succeeded without permission")
			}
			if !errors.Is(err, os.ErrPermission) {
				t.Fatal(err)
			}
		}
		if os.Getenv("DRE_TEST_MODE") == "rw" {
			if e == nil || !strings.Contains(e.Error(), "read-only") {
				t.Fatalf("writable disk admitted or wrong refusal: %v", e)
			}
			continue
		}
		if e != nil {
			t.Fatal(e)
		}
		b := o.Block
		if o.Size != n || b.Start != start || b.Capacity != 32<<20 || b.Logical != sector || b.Physical < sector || b.Sequence == 0 || b.Number == "" || b.Disk == "" || !b.ReadOnly || len(b.Session) != 64 {
			t.Fatalf("bad geometry %+v", b)
		}
		if part {
			if b.Number == base.Number || b.Disk != base.Disk || b.Sequence != base.Sequence || b.Session != base.Session {
				t.Fatal("lost disk binding")
			}
		} else {
			if b.Number != b.Disk {
				t.Fatal("whole disk identity")
			}
			base = b
		}
		again, e := BlockMetadata(p)
		j, e2 := json.Marshal(o)
		var round c.Origin
		if e != nil || again != o || e2 != nil || json.Unmarshal(j, &round) != nil || round != o || strings.Contains(string(j), "whole") {
			t.Fatal("unstable or excessive metadata")
		}
	}
}
