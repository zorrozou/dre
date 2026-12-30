package xfs

import (
	"bytes"
	"context"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func testBucketHistory(rel uint32) (*bucketWindow, []byte) {
	live := make([]byte, 512)
	copy(live, "XAGI")
	be.PutUint32(live[4:], 1)
	be.PutUint32(live[16:], 256)
	be.PutUint32(live[28:], 33)
	for off := 40; off < 296; off += 4 {
		be.PutUint32(live[off:], 0xffffffff)
	}
	be.PutUint64(live[320:], 103)
	w := &bucketWindow{count: 3}
	for i := range w.rows[:w.count] {
		n := min(296, 128*(1+(40+int(rel%64)*4)/128))
		b := bytes.Clone(live[:n])
		w.rows[i] = bucketImage{at: uint64(103 - i), body: b}
		if i != 0 {
			be.PutUint32(b[28:], 32)
		}
		if i == 1 {
			be.PutUint32(b[40+int(rel%64)*4:], rel)
		}
	}
	return w, live
}

func TestUnlinkedBucketEndpoints(t *testing.T) {
	for rel := uint32(64); rel < 128; rel++ {
		w, live := testBucketHistory(rel)
		if !w.confirms(live, rel, 103, 102, 101, nil) {
			t.Fatal("missing", rel)
		}
		if w.confirms(live, rel+64, 103, 102, 101, nil) || w.confirms(live, rel, 103, 101, 102, nil) || w.confirms(live[:320], rel, 103, 102, 101, nil) {
			t.Fatal("wrong member or endpoint", rel)
		}
		for i := range w.rows[:w.count] {
			row := &w.rows[i]
			for _, off := range []int{0, 8, 12, 16, 20, 24, 28, 31, 35, 39, 41, 40 + int(rel%64)*4, len(row.body) - 1} {
				row.body[off] ^= 1
				if w.confirms(live, rel, 103, 102, 101, nil) {
					t.Fatal("changed prefix", rel, i, off)
				}
				row.body[off] ^= 1
			}
			row.at++
			if w.confirms(live, rel, 103, 102, 101, nil) {
				t.Fatal("wrong stamp", rel, i)
			}
			row.at--
			whole := row.body
			row.body = row.body[:40+int(rel%64)*4+3]
			if w.confirms(live, rel, 103, 102, 101, nil) {
				t.Fatal("missing byte", rel, i)
			}
			row.body = whole
		}
		live[295] ^= 1
		if w.confirms(live, rel, 103, 102, 101, nil) {
			t.Fatal("unresolved bucket", rel)
		}
	}
}

func TestUnlinkedBucketOverlap(t *testing.T) {
	d := &disk{geometry: geometry{sector: 512, block: 4096, agblocks: 64, ags: 3, blocks: 192, reflink: true, aliasRelease: true}}
	target := f.Span{Offset: 64*4096 + 1024, Length: 512}
	head := make([]byte, 24)
	le.PutUint16(head, 0x123c)
	le.PutUint16(head[2:], 2)
	le.PutUint16(head[4:], 7<<11)
	le.PutUint16(head[6:], 1)
	le.PutUint64(head[8:], uint64(target.Offset)/512)
	le.PutUint32(head[16:], 1)
	le.PutUint32(head[20:], 3)
	parts := [][]byte{head, make([]byte, 256)}
	sequence := func() bucketLog {
		var j bucketLog
		for i := uint64(4); i >= 2; i-- {
			j.observe(d, logRecord{lsn: i}, target, parts)
		}
		w := j.groups[1]
		if w == nil || w.invalid || w.count != 3 || w.rows[2].at != 2 {
			t.Fatal("unusable baseline")
		}
		parts[1][0]++
		if w.rows[0].body[0] == parts[1][0] {
			t.Fatal("retained mutable log buffer")
		}
		return j
	}
	j := sequence()
	j.observe(d, logRecord{lsn: 1}, target, parts)
	if j.groups[1].invalid || j.groups[1].count != 4 {
		t.Fatal("missing earlier record")
	}
	j = sequence()
	j.observe(d, logRecord{lsn: 2}, target, parts)
	if !j.groups[1].invalid {
		t.Fatal("ambiguous stamp")
	}
	var b bucketLog
	b.observe(d, logRecord{lsn: 4}, f.Span{Offset: target.Offset - 512, Length: 1024}, nil)
	if !b.groups[1].invalid {
		t.Fatal("overlapping cancelled buffer")
	}
	b = bucketLog{}
	b.observe(d, logRecord{lsn: 4, inodes: []inode{{mode: directory, number: 2}, {mode: directory, number: 3}}}, target, parts)
	if b.groups[1].rows[0].dir != ^uint64(0) {
		t.Fatal("two directories")
	}
	b = bucketLog{groups: make(map[uint64]*bucketWindow)}
	for n := 2; n < maxBucketGroups+2; n++ {
		b.groups[uint64(n)] = &bucketWindow{}
	}
	b.observe(d, logRecord{lsn: 4}, target, parts)
	if !b.stopped || b.groups != nil {
		t.Fatal("group cap")
	}
	// Incomplete journal coverage never permits fallback.
	s := &scanner{d: d}
	if proof, err := s.nodeRetirement(context.Background(), inode{}, nil); proof != "" || err != nil {
		t.Fatal(proof, err)
	}
}

// One directory is being updated while previously unlinked files are
// being retired. A shared commit does not excuse an unobserved head.
func TestUnlinkedBucketSharedCommit(t *testing.T) {
	_, live := testBucketHistory(71)
	be.PutUint32(live[28:], 58)
	be.PutUint64(live[320:], 104)
	history := func() *bucketWindow {
		w := &bucketWindow{count: 4}
		for i := 0; i < w.count; i++ {
			b := bytes.Clone(live[:128])
			be.PutUint32(b[28:], uint32(58-i))
			if i > 0 {
				n := uint32(72 - i)
				be.PutUint32(b[40+4*(n%64):], n)
			}
			w.rows[i] = bucketImage{at: uint64(104 - i), body: b}
		}
		return w
	}
	check := func(n uint32, at uint64, insert bool) bool {
		if insert {
			return n == 71 && at == 103 || n == 70 && at == 102
		}
		return n == 69 && at == 102 || n == 70 && at == 103 || n == 71 && at == 104
	}
	w := history()
	both := func(w *bucketWindow, other checkOtherHead) bool {
		return w.confirms(live, 70, 103, 102, 100, other) && w.confirms(live, 71, 104, 103, 100, other)
	}
	if !both(w, check) || both(w, nil) || w.confirms(live, 70, 103, 102, 102, check) {
		t.Fatal("incorrectly accepted or rejected joined transitions")
	}
	for i, change := range []func(*bucketWindow){
		func(w *bucketWindow) { w.rows[0].body[11]++ },
		func(w *bucketWindow) { w.rows[2].body[31]++ },
		func(w *bucketWindow) { w.rows[3].body[63]++ },
		func(w *bucketWindow) { w.rows[1].body[67]++ },
		func(w *bucketWindow) { w.rows[2].body[67] ^= 64 },
		func(w *bucketWindow) { w.rows[1].body = w.rows[1].body[:67] },
		func(w *bucketWindow) { w.rows[1].at++ },
		func(w *bucketWindow) { w.rows[3].at = 99 },
		func(w *bucketWindow) { w.count-- },
		func(w *bucketWindow) { w.invalid = true },
	} {
		w = history()
		change(w)
		if both(w, check) {
			t.Fatal("accepted inconsistent bucket", i)
		}
	}
	// Two retirements and one insertion in one commit. Count both
	// returns and verify each independently against its own inode.
	w = history()
	be.PutUint32(w.rows[2].body[60:], 69)
	be.PutUint32(w.rows[2].body[28:], 55)
	checkTwo := func(n uint32, at uint64, insert bool) bool { return !insert && at == 103 && (n == 69 || n == 70) }
	if !w.confirms(live, 71, 104, 103, 100, checkTwo) || w.confirms(live, 71, 104, 103, 100, check) {
		t.Fatal("unaccounted second retirement")
	}
}
