package dre_test

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"github.com/zorrozou/dre/pkg/dre"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type stub struct{ version string }

func (s *stub) Spec() f.Spec                                             { return f.Spec{Name: "stub", Version: s.version} }
func (*stub) Probe(context.Context, f.Volume) (f.Probe, error)           { panic("unexpected read") }
func (*stub) Open(context.Context, f.Volume, f.Probe) (f.Scanner, error) { panic("unexpected open") }

type descriptive struct {
	*stub
	codecs []string
}

func (s descriptive) Features() f.Features { return f.Features{Live: true, Codecs: s.codecs} }

func TestDeclaredScope(t *testing.T) {
	base, err := dre.Describe()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, v := range base {
		names = append(names, v.Name)
		if v.Version == "" || (v.Kind == "filesystem") != (v.Features != nil) {
			t.Fatal(v)
		}
		switch v.Name {
		case "ext4":
			if !slices.Equal(v.ProbeBlockFormats, []string{"gzip", "lucene", "zip"}) {
				t.Fatal(v)
			}
			if !slices.Equal(v.ProbeBlockSizes, []int64{1024, 2048, 4096, 8192, 16384, 32768, 65536}) {
				t.Fatal(v)
			}
			if !slices.Equal(v.Methods, []string{"aggressive", "backup", "backup-gdt", "fast-commit", "journal", "normal", "orphan", "prior-journal", "prior-orphan", "prior-orphan-home", "prior-orphan-log", "prior-unmount", "raw-gzip-leaves", "raw-gzip-tree", "raw-leaves", "raw-tree", "raw-zip-leaves", "raw-zip-tree", "replay", "replay-empty", "replay-journal", "replay-orphan", "replay-points"}) {
				t.Fatal(v)
			}
		case "btrfs":
			if !v.Locate || !v.MultiDevice || v.Features.Deleted || !v.Features.RetainedSnapshots || !slices.Equal(v.Features.Codecs, []string{"lzo1x", "zlib", "zstd"}) {
				t.Fatal(v)
			}
		case "romfs":
			if !v.Locate || v.MultiDevice || !v.Features.Live || v.Features.Deleted || len(v.Features.Codecs) != 0 {
				t.Fatal(v)
			}
		case "udf":
			if v.MultiDevice || !v.Features.Live || v.Features.Deleted || len(v.Features.Codecs) != 0 {
				t.Fatal(v)
			}
		case "cramfs":
			if v.MultiDevice || !v.Features.Live || v.Features.Deleted || !slices.Equal(v.Features.Codecs, []string{"zlib"}) {
				t.Fatal(v)
			}
		case "erofs":
			if !v.MultiDevice || !v.Features.Live || v.Features.Deleted || !slices.Equal(v.Features.Codecs, []string{"deflate", "lz4", "zstd"}) {
				t.Fatal(v)
			}
		case "squashfs":
			if v.MultiDevice || !v.Features.Live || v.Features.Deleted || !slices.Equal(v.Features.Codecs, []string{"lz4", "lzo1x", "xz", "zlib", "zstd"}) {
				t.Fatal(v)
			}
		case "jffs2":
			if v.MultiDevice || !v.Features.Live || !v.Features.Deleted || !slices.Equal(v.Features.Codecs, []string{"lzo1x", "rtime", "zlib"}) {
				t.Fatal(v)
			}
		case "ntfs":
			if !v.Locate || !v.Features.Live || !v.Features.Deleted || !slices.Equal(v.Methods, []string{"backup-boot", "bitmap-mirror", "directory-index", "root-index", "standard"}) || !slices.Equal(v.Features.Codecs, []string{"lznt1"}) {
				t.Fatal(v)
			}
		case "overlay":
			if !v.MultiDevice || v.Features.Deleted || !v.Features.MergedNamespace {
				t.Fatal(v)
			}
		}
	}
	if !slices.Equal(names, dre.Drivers()) {
		t.Fatal(names)
	}
	raw := &stub{"1"}
	eng, err := dre.New(raw)
	if err != nil {
		t.Fatal(err)
	}
	desc, err := eng.Describe()
	if err != nil {
		t.Fatal(err)
	}
	index := slices.Index(eng.Drivers(), "stub")
	if index < 0 || len(desc) != len(base)+1 || desc[index].Features != nil {
		t.Fatal(desc)
	}
	raw.version = "2"
	if _, err = eng.Describe(); err == nil {
		t.Fatal("stale registration accepted")
	}
	d := descriptive{raw, []string{"zlib"}}
	eng, err = dre.New(d)
	if err != nil {
		t.Fatal(err)
	}
	desc, err = eng.Describe()
	if err != nil || !desc[index].Features.Live {
		t.Fatal(desc, err)
	}
	desc[index].Features.Codecs[0] = "changed"
	if d.codecs[0] != "zlib" {
		t.Fatal("caller mutated shared driver")
	}
	after, err := dre.Describe()
	if err != nil || !reflect.DeepEqual(base, after) {
		t.Fatal(err)
	}
}
