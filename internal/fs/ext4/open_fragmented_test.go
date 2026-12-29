package ext4

import (
	"bytes"
	"context"
	"errors"
	"testing"
)

func fragmentedEdit() inode {
	v := sampleOpenExtent(6*4096-249, 12)
	le.PutUint16(v.bytes[42:], 3)
	for i, r := range []editRun{{0, 600, 2}, {2, 900, 1}, {3, 520, 3}} {
		b := v.bytes[52+12*i:]
		le.PutUint32(b, uint32(r.logical))
		le.PutUint16(b[4:], uint16(r.count))
		le.PutUint32(b[8:], uint32(r.start))
	}
	return v
}

func TestFragmentedEdit(t *testing.T) {
	v := fragmentedEdit()
	m, ok := readEditLayout(v, 4096)
	if !ok || m.n != 3 || m.blocks != 6 || !m.prefixOf(m) {
		t.Fatal(m)
	}
	first := m
	first.n, first.blocks = 2, 3
	if !first.prefixOf(m) || m.prefixOf(first) {
		t.Fatal("tail boundary")
	}
	shorter := m
	shorter.blocks--
	shorter.runs[2].count--
	if !shorter.prefixOf(m) || m.prefixOf(shorter) {
		t.Fatal("last extent")
	}
	for _, bad := range []func(*inode){
		func(v *inode) { le.PutUint16(v.bytes[42:], 5) },
		func(v *inode) { le.PutUint16(v.bytes[42:], 0) },
		func(v *inode) { le.PutUint16(v.bytes[68:], 0) },
		func(v *inode) { le.PutUint16(v.bytes[68:], 0x8001) },
		func(v *inode) { le.PutUint32(v.bytes[72:], 601) },
		func(v *inode) { le.PutUint32(v.bytes[84:], 0) },
		func(v *inode) { le.PutUint32(v.bytes[84:], 899) },
		func(v *inode) { le.PutUint32(v.bytes[76:], 4) },
		func(v *inode) { v.bytes[28]++ }, func(v *inode) { v.bytes = v.bytes[:108] },
	} {
		x := fragmentedEdit()
		bad(&x)
		if _, ok := readEditLayout(x, 4096); ok {
			t.Fatal("accepted contradictory record")
		}
	}
	newer := m
	newer.runs[0].start++
	if newer.prefixOf(m) {
		t.Fatal("relocation")
	}
	newer = m
	newer.runs[0].count--
	if newer.prefixOf(m) {
		t.Fatal("interior shrink")
	}
	for _, q := range []int64{-1, 0, 1000, 2049, 131072} {
		if _, ok := readEditLayout(v, q); ok {
			t.Fatal("invalid block width")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	d := &disk{}
	d.block, d.bpg, d.blocks = 4096, 512, 2048
	if _, e := m.groups(ctx, d); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	m.blocks = maxOrphanBlocks + 1
	if _, e := m.groups(t.Context(), d); e == nil {
		t.Fatal("unbounded edit")
	}
	owner := closedOrphan{last: v}
	// Residue outside the last declared extent is not a fourth run.
	le.PutUint32(v.bytes[96:], 777)
	now := sampleOpenExtent(0, 12)
	copy(now.bytes[88:100], v.bytes[88:100])
	le.PutUint32(now.bytes[64:], 2)
	le.PutUint32(now.bytes[76:], 3)
	if !owner.clearedRoots(now) {
		t.Fatal("stable unused slot")
	}
	for _, i := range []int{52, 56, 60, 64, 68, 72, 76, 80, 84, 88, 96} {
		bad := now
		bad.bytes = bytes.Clone(now.bytes)
		bad.bytes[i] ^= 1
		if owner.clearedRoots(bad) {
			t.Fatal("changed slot", i)
		}
	}
}

func FuzzEditExtentPrefix(f *testing.F) {
	f.Add(uint32(900), uint32(520), uint16(3), uint32(3))
	f.Add(uint32(600), uint32(520), uint16(3), uint32(3))
	f.Add(uint32(900), uint32(520), uint16(0x8003), uint32(3))
	f.Add(uint32(900), uint32(899), uint16(3), uint32(3))
	f.Add(uint32(900), uint32(740), uint16(3), uint32(3))
	f.Fuzz(func(t *testing.T, second, third uint32, n uint16, logical uint32) {
		v := fragmentedEdit()
		le.PutUint32(v.bytes[72:], second)
		le.PutUint32(v.bytes[84:], third)
		le.PutUint16(v.bytes[80:], n)
		le.PutUint32(v.bytes[76:], logical)
		valid := n == 3 && logical == 3 && second != 0 && third != 0
		seen := map[uint64]bool{}
		for _, block := range []uint64{600, 601, uint64(second), uint64(third), uint64(third) + 1, uint64(third) + 2} {
			if seen[block] {
				valid = false
			}
			seen[block] = true
		}
		m, ok := readEditLayout(v, 4096)
		base, _ := readEditLayout(fragmentedEdit(), 4096)
		if ok != valid || ok && m.prefixOf(base) != (second == 900 && third == 520) {
			t.Fatal("prefix", second, third, n, logical, ok, m)
		}
	})
}
