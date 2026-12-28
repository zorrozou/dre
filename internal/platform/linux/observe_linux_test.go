package linux

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestDeviceNumbers(t *testing.T) {
	for _, v := range [][2]uint32{{0, 0}, {7, 0}, {8, 17}, {259, 1024}, {4095, 1048575}, {65537, 16777216}, {math.MaxUint32, math.MaxUint32}} {
		a, b := uint64(v[0]), uint64(v[1])
		dev := a&4095<<8 | a&^4095<<32 | b&255 | b&^255<<12
		if number(dev) != fmt.Sprintf("%d:%d", a, b) {
			t.Fatal("major/minor encoding")
		}
	}
}

func TestGeometry(t *testing.T) {
	top := t.TempDir()
	node := top + "/p"
	for _, d := range []string{"queue", "holders", "slaves", "p/holders"} {
		if e := os.MkdirAll(filepath.Join(top, d), 0700); e != nil {
			t.Fatal(e)
		}
	}
	valid := map[string]string{"diskseq": "83", "dev": "8:0", "p/dev": "8:1", "ro": "1", "p/ro": "1", "queue/logical_block_size": "4096", "queue/physical_block_size": "4096", "size": "32768", "p/start": "2048", "p/size": "30720", "p/partition": "1"}
	write := func(p, v string) {
		t.Helper()
		if e := os.WriteFile(top+"/"+p, []byte(v), 0600); e != nil {
			t.Fatal(e)
		}
	}
	for p, v := range valid {
		write(p, v+"\n")
	}
	if diskPath, e := disk(node); e != nil || diskPath != top {
		t.Fatal("partition parent")
	}
	for _, q := range []struct{ path, raw string }{
		{"diskseq", "0\n"}, {"diskseq", "1"}, {"diskseq", "1\n2\n"}, {"diskseq", "+3\n"}, {"diskseq", "03\n"},
		{"ro", "0\n"}, {"p/ro", "0\n"}, {"queue/logical_block_size", "256\n"}, {"queue/logical_block_size", "1536\n"},
		{"queue/logical_block_size", "131072\n"}, {"queue/physical_block_size", "512\n"}, {"queue/physical_block_size", "6144\n"},
		{"size", "18014398509481984\n"}, {"size", "32769\n"}, {"p/size", "0\n"}, {"p/size", "32768\n"},
		{"p/size", "30719\n"}, {"p/start", "2040\n\n"}, {"p/start", "-1\n"}, {"p/start", "1\n"}, {"p/start", "2056\n"},
		{"holders/active", ""}, {"p/holders/active", ""}, {"slaves/stack", ""},
	} {
		write(q.path, q.raw)
		if _, e := geometry(node, top); e == nil {
			t.Fatalf("accepted %s=%q", q.path, q.raw)
		}
		if v, ok := valid[q.path]; ok {
			write(q.path, v+"\n")
		} else if e := os.Remove(top + "/" + q.path); e != nil {
			t.Fatal(e)
		}
	}
	o, e := geometry(node, top)
	if e != nil || o.Size != 15<<20 || o.Block.Start != 1<<20 || o.Block.Sequence != 83 {
		t.Fatal("exact boundary", e)
	}
}
