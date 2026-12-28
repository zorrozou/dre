package ext4

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Keep the truth outside the image. The e2fsprogs tools read the ordinary
// volume directly. No ext4 bytes are edited for this check.
func TestSystemBlockInventory(t *testing.T) {
	dir := os.Getenv("DRE_EXT4_SYSTEM_BLOCKS")
	if dir == "" {
		t.Skip("requires offline e2fsprogs fixture")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "truth.json"))
	if err != nil {
		t.Fatal(err)
	}
	var wanted map[string][]int64
	if err = json.Unmarshal(raw, &wanted); err != nil {
		t.Fatal(err)
	}
	input, err := os.Open(filepath.Join(dir, "volume.img"))
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	stat, err := input.Stat()
	if err != nil || !stat.Mode().IsRegular() || stat.Mode().Perm()&0222 != 0 {
		t.Fatal(stat, err)
	}
	view, err := f.ReaderView("ext4", "1", input, stat.Size(), nil)
	if err != nil {
		t.Fatal(err)
	}
	vol, err := f.NewVolume("ext4", "1", []f.Member{{ID: "data", Role: "data", Version: "1", Size: stat.Size(), View: view}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	drv := Driver{}
	p, err := drv.Probe(ctx, vol)
	if err != nil || !p.Matched || p.Unsupported != "" {
		t.Fatal(err, p)
	}
	s, err := drv.Open(ctx, vol, p)
	if err != nil {
		t.Fatal(err)
	}
	d := s.(*scanner).d
	if len(wanted["payload"]) == 0 || len(wanted["headers"]) < 2 || len(wanted["directories"]) == 0 {
		t.Fatal("incomplete oracle")
	}
	// Ask the ordinary mapper as well as the reservation index. Block
	// zero is outside the mapper's input range on all supported layouts.
	ordinary := mapper{ctx: ctx, d: d, in: inode{num: uint32(d.inodes), kind: modeFile, links: 1}}
	if d.systemInode(ordinary.in.num) {
		t.Fatal("need a non-system control")
	}
	total := 0
	for name, blocks := range wanted {
		missed := 0
		for _, b := range blocks {
			if b < 0 || b >= d.blocks {
				t.Fatal(name, b)
			}
			if d.metadataBlock(b) != (name != "payload") {
				missed++
			}
			if b > 0 {
				allowed, err := ordinary.available(b)
				if err != nil || allowed != (name == "payload") {
					t.Fatalf("%s: unexpected content decision for block %d (%v, %v)", name, b, allowed, err)
				}
			}
		}
		if missed > 0 {
			t.Errorf("%s: %d of %d reservations differ", name, missed, len(blocks))
		}
		total += len(blocks)
	}
	// A real, validated internal journal must still be available to
	// the metadata consumer, and not to the overlay file interface.
	if id := d.journalInode; id != 0 {
		in, err := d.inodeAt(ctx, int64(id))
		if err != nil {
			t.Fatal(err)
		}
		runs, err := d.mapping(ctx, in)
		if err != nil || len(runs) == 0 {
			t.Fatal(err, runs)
		}
		for _, r := range runs {
			if r.State != f.Data {
				t.Fatal(r)
			}
		}
		if _, err := d.active(ctx, id); err == nil {
			t.Fatal("system identity accepted as layer file")
		}
	}
	t.Logf("system and control blocks %d, roles %d", total, len(wanted))
}

// Compare against independently enumerated superblock groups, including
// sparse_super2 layouts that do not use group 1 for a backup.
func TestBackupPlacementForNormalMapping(t *testing.T) {
	sparse := map[int64]bool{0: true, 1: true}
	for _, base := range []int64{3, 5, 7} {
		for i := base; i < 4096; i *= base {
			sparse[i] = true
		}
	}
	for _, tc := range []struct {
		placement superPlacement
		groups    map[int64]bool
	}{
		{superPlacement{extra: 2}, nil},
		{superPlacement{extra: 2, sparse: true}, sparse},
		{superPlacement{extra: 2, sparse: true, two: true, first: 23, second: 4095}, map[int64]bool{0: true, 23: true, 4095: true}},
	} {
		d := disk{geometry: geometry{groups: 4096, block: 4096, bpg: 4096, descSize: 64, placement: tc.placement}}
		for group := int64(0); group < d.groups; group++ {
			for _, offset := range []int64{0, 1, 64, 65, 66, 67, 4095} {
				want := offset < 67 && (tc.groups == nil || tc.groups[group])
				if d.metadataBlock(group*d.bpg+offset) != want {
					t.Fatal(tc.placement, group, offset)
				}
			}
		}
	}
}

func TestInternalMetadataReaders(t *testing.T) {
	d := disk{geometry: geometry{block: 4096, firstInode: 11, reserved: []uint32{8, 15}},
		system:          []systemRange{{400, 480, 8}, {520, 522, 15}, {700, 702, 0}},
		directoryBlocks: map[uint64]dirLocation{800: {dir: directory{num: 99}}}}
	for _, tc := range []struct {
		in  inode
		own int64
	}{
		{inode{num: 8, links: 1, kind: modeFile}, 400},
		{inode{num: 15, links: 1, kind: modeFile}, 520},
		{inode{num: 99, links: 1, kind: modeDir}, 800},
		{inode{num: 99, links: 1, kind: modeFile}, 0},
		{inode{num: 8, links: 0, kind: modeFile, deleted: true}, 0},
		{inode{num: 16, links: 1, kind: modeFile}, 0},
	} {
		m := mapper{d: &d, in: tc.in}
		for _, at := range []int64{400, 520, 700, 800} {
			if m.reserved(at) != (at != tc.own) {
				t.Fatal(at, tc.own)
			}
			prior := m
			prior.prior = &priorTree{}
			if !prior.reserved(at) {
				t.Fatal("prior claim", at, tc.own)
			}
		}
		for _, at := range []int64{399, 480, 519, 522, 699, 702, 799, 801} {
			if m.reserved(at) {
				t.Fatal("adjacent", at)
			}
		}
	}
}

func TestIndexBlockBoundaries(t *testing.T) {
	// The oracle marks individual bytes. Cover both ends, adjacent pages,
	// a truncated final block and two runs in opposite physical order.
	const block = 1024
	size := int64(5*block + 29)
	for mask := 0; mask < 1<<6; mask++ {
		m := mapper{ctx: t.Context(), in: inode{size: size}, d: &disk{geometry: geometry{block: block}}}
		for i := 5; i >= 0; i-- {
			if (1<<i)&mask != 0 {
				m.indexBlocks = append(m.indexBlocks, int64(i+10)*block)
			}
		}
		if e := m.push(block*2, block*14, f.Data, "first"); e != nil {
			t.Fatal(e)
		}
		if e := m.hole(block * 3); e != nil {
			t.Fatal(e)
		}
		if e := m.push(size, block*10, f.Data, "second"); e != nil {
			t.Fatal(e)
		}
		runs, e := m.finishRuns()
		if e != nil {
			t.Fatal(e)
		}
		var end int64
		for _, r := range runs {
			if r.Offset != end || r.Length <= 0 {
				t.Fatal(mask, r)
			}
			end = r.End()
			for pos := r.Offset; pos < end; pos++ {
				if pos >= block*2 && pos < block*3 {
					if r.State != f.Zero {
						t.Fatal(pos, r)
					}
					continue
				}
				physical := block*14 + pos
				if pos >= block*3 {
					physical = block*7 + pos
				}
				if mask&(1<<(physical/block-10)) != 0 {
					if r.State != f.Missing || r.Reason != "file mapping index block" || r.Member != "" {
						t.Fatal(mask, pos, r)
					}
				} else if r.State != f.Data || r.Physical+(pos-r.Offset) != physical {
					t.Fatal(mask, pos, r)
				}
			}
		}
		if end != size {
			t.Fatal(mask, end)
		}
	}
}
