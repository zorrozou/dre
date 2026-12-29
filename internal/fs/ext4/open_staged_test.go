package ext4

import (
	"slices"
	"testing"
)

// An existing run and one separate reservation. Materialize its two
// edges in either order, leaving an untouched middle. No test uses the
// production parser to construct its expected conversions.
func stagedEdit(counter uint32, total, left, right int64) inode {
	v := sampleOpenExtent((2+total)*4096-37, counter)
	n := uint16(0)
	add := func(logical, addr, count int64, unwritten bool) {
		if count == 0 {
			return
		}
		at := 52 + 12*int(n)
		le.PutUint32(v.bytes[at:], uint32(logical))
		if unwritten {
			count += 32768
		}
		le.PutUint16(v.bytes[at+4:], uint16(count))
		le.PutUint32(v.bytes[at+8:], uint32(addr))
		n++
	}
	add(0, 200, 2, false)
	add(2, 500, left, false)
	add(2+left, 500+left, total-left-right, true)
	add(2+total-right, 500+total-right, right, false)
	le.PutUint16(v.bytes[42:], n)
	return v
}

func checkStagedReservation(t *testing.T, l, middle, r int64, rightFirst bool, fault int) {
	t.Helper()
	total := l + middle + r
	a, b := l, int64(0)
	first := editRun{2, 500, l}
	last := editRun{2 + l + middle, 500 + l + middle, r}
	if rightFirst {
		a, b = 0, r
		first, last = last, first
	}
	v := []inode{stagedEdit(1, total, 0, 0), stagedEdit(2, total, a, b), stagedEdit(3, total, a, b), stagedEdit(4, total, l, r), stagedEdit(5, total, l, r)}
	// The two controls duplicate each of the conversion records. An
	// identical journal observation alone does not confirm an edit.
	switch fault {
	case 1:
		v[2] = v[1]
	case 2:
		v[4] = v[3]
	case 3:
		v[2] = stagedEdit(3, total, l, r)
	case 4:
		v[3] = stagedEdit(4, total, a, b)
	case 5:
		v[2].bytes[72] ^= 1
	case 6:
		v[4].bytes[96] ^= 1
	case 7:
		v[2] = stagedEdit(3, total, 0, 0)
	case 8:
		v[4] = stagedEdit(5, total, a, b)
	case 9:
		le.PutUint32(v[2].bytes[16:], 32)
	case 10:
		le.PutUint32(v[4].bytes[36:], 4)
	case 11:
		v[3].size--
	case 12:
		v[1].bytes[57] ^= 128
	case 13:
		v[1] = stagedEdit(2, total, l, r)
		v[2] = stagedEdit(3, total, l, r)
	case 14:
		v[3].bytes[72] ^= 1
		v[4].bytes[72] ^= 1
	}
	live := v[0]
	live.links = 1
	m, ok := committedEditRoot(live, 4096)
	if total+2 > maxOrphanBlocks {
		if ok {
			t.Fatal("accepted oversized initial reservation", total)
		}
		return
	}
	if !ok {
		t.Fatal("rejected initial layout", total)
	}
	now := sampleOpenExtent(0, 5)
	now.dtime = 50
	o := closedOrphan{blockSize: 4096, last: v[4], latest: 2, unlink: 8, release: 1}
	seq := []inode{v[4], v[3], v[3], v[2], v[1], v[1], v[0]}
	observed := true
	for i, in := range seq {
		if !o.observe(now, in, 2+i) {
			observed = false
			break
		}
	}
	var changes []reservationChange
	if observed && o.confirmEdits(live, now) {
		changes = o.reservationFills(live, 4096, m)
	}
	var want []reservationChange
	if fault == 0 {
		want = []reservationChange{{first, 7}, {last, 4}}
	}
	if !slices.Equal(changes, want) {
		t.Fatal(l, middle, r, rightFirst, fault, changes, want)
	}
}

func TestStagedReservation(t *testing.T) {
	checkStagedReservation(t, 170, 170, 170, false, 0)
	checkStagedReservation(t, 170, 170, 171, false, 0)
	for _, rightFirst := range []bool{false, true} {
		for fault := 0; fault <= 14; fault++ {
			checkStagedReservation(t, 1, 4, 3, rightFirst, fault)
		}
	}
}

func FuzzStagedReservation(f *testing.F) {
	f.Add(uint8(169), uint8(169), uint8(169), uint8(0))
	f.Add(uint8(169), uint8(169), uint8(170), uint8(0))
	f.Add(uint8(2), uint8(13), uint8(4), uint8(0))
	f.Add(uint8(4), uint8(1), uint8(1), uint8(128))
	f.Add(uint8(1), uint8(7), uint8(2), uint8(13))
	f.Fuzz(func(t *testing.T, a, b, c, flags uint8) {
		checkStagedReservation(t, 1+int64(a), 1+int64(b), 1+int64(c), flags&128 != 0, int(flags&127)%15)
	})
}
