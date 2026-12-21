package ext4

import (
	"bytes"
	"context"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"os"
	"testing"
)

func TestMalformedVolumes(t *testing.T) {
	for _, kind := range []string{"empty", "invalid", "too-big", "checksum", "unknown", "bitmap", "oversized"} {
		b := make([]byte, 4096)
		s := b[1024:]
		if kind != "empty" {
			le.PutUint16(s[56:], 0xef53)
		}
		switch kind {
		case "too-big":
			le.PutUint32(s[24:], 55)
		case "checksum":
			le.PutUint32(s[100:], 0x400)
			s[0x175] = 1
		case "unknown":
			le.PutUint32(s[96:], 1<<31)
		case "bitmap":
			le.PutUint32(s[20:], 1)
			le.PutUint32(s[4:], 4)
			le.PutUint32(s, 128)
		case "oversized":
			le.PutUint32(s[96:], 0x80)
			le.PutUint16(s[254:], 64)
			le.PutUint32(s[0x150:], 1<<31)
		}
		v, _ := f.ReaderView("disk", "1", bytes.NewReader(b), int64(len(b)), nil)
		_, p, e := geometryOf(context.Background(), f.Member{ID: "d", View: v, Size: int64(len(b))})
		if e != nil || p.Matched != (kind != "empty") || p.Matched && p.Unsupported == "" {
			t.Fatal(kind, p, e)
		}
	}
}

// Optional real-image check. Only the test fixture builder sets this variable.
func TestLabVolume(t *testing.T) {
	path := os.Getenv("DRE_EXT4_TEST_IMAGE")
	if path == "" {
		t.Skip("no generated lab image")
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		t.Fatal(err)
	}
	v, err := f.ReaderView("ext4", "1", file, info.Size(), nil)
	if err != nil {
		t.Fatal(err)
	}
	m := f.Member{ID: "data", Role: "data", Version: "1", View: v, Size: info.Size()}
	ctx := context.Background()
	_, p, e := geometryOf(ctx, m)
	if e != nil || !p.Matched || p.Unsupported != "" {
		t.Fatal(e, p)
	}
	d, e := openDisk(ctx, m, p)
	if e != nil {
		t.Fatal(e)
	}
	root, e := d.inodeAt(ctx, 2)
	if e != nil || root.kind != modeDir {
		t.Fatal(e, root.num)
	}
	if active, e := d.allocation(ctx, 0, 1, true); e != nil || !active {
		t.Fatal(e)
	}
	if taken, e := d.blockUsed(ctx, d.groupsData[0].table); e != nil || !taken {
		t.Fatal(e)
	}
	if _, e = d.mapping(ctx, root); e != nil {
		t.Fatal(e)
	}
	t.Log("volume", p.VolumeID, "block", d.block, "inode", d.inodeSize, "groups", d.groups)
}
