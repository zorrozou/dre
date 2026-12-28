package job

import (
	"encoding/json"
	"errors"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func TestCheckpointCapacity(t *testing.T) {
	for _, n := range []int{-1, 0, 1, MaxState - 1, MaxState, MaxState + 1, 32 << 20, c.MaxCheckpointBytes, c.MaxCheckpointBytes + 1} {
		p := c.PlanSpec{Schema: c.Schema, Algorithm: c.Algorithm}
		p.Request.Budget.CheckpointBytes = n
		if n != 0 {
			p.Algorithm += c.CheckpointVersion
		}
		raw, e := json.Marshal(p)
		if e != nil {
			t.Fatal(e)
		}
		p.ID = checksum(raw)
		allowed := n == 0 || n >= MaxState && n <= c.MaxCheckpointBytes
		if validCapacity(p, p.ID) != allowed {
			t.Fatal(n)
		}
		if n != 0 {
			if validCapacity(p, "other") {
				t.Fatal(n)
			}
			p.Algorithm = c.Algorithm
			if validCapacity(p, p.ID) {
				t.Fatal("missing declaration")
			}
		} else {
			p.Algorithm += c.CheckpointVersion
			if validCapacity(p, p.ID) {
				t.Fatal("unexpected tag")
			}
		}
	}
}
func TestExtendedBounds(t *testing.T) {
	store, st, _ := testCatalog(t)
	st.Plan.Request.Budget.CheckpointBytes = c.MaxCheckpointBytes
	if e := store.Save(st); !errors.Is(e, c.ErrCorrupt) {
		t.Fatal("unbound budget", e)
	}
	if e := store.BeginPublication(st).Save(st); !errors.Is(e, c.ErrCorrupt) {
		t.Fatal("writer", e)
	}
	const total = MaxState*2 + 7
	p := pageRef{Digest: checksum([]byte("page")), Size: MaxState}
	pages := []pageRef{p, p}
	for _, n := range []int{0, MaxState, MaxState*2 - 1, MaxState * 2, total} {
		remain := n
		if ok := validParts(pages, 4, 260, 128, 260, &remain); ok != (n >= MaxState*2) || ok && remain != n-2*MaxState {
			t.Fatal(n, ok, remain)
		}
	}
	for i := 0; i < 5; i++ {
		budget := total
		size, tail, rows, maxRows := MaxState, 4, 260, 260
		switch i {
		case 0:
			size++
		case 1:
			rows--
		case 2:
			tail = 128
		case 3:
			tail = -1
		case 4:
			maxRows--
		}
		page := p
		page.Size = size
		if validParts([]pageRef{page, p}, tail, rows, 128, maxRows, &budget) {
			t.Fatal(i)
		}
	}
}
func FuzzCheckpointParts(f *testing.F) {
	f.Add(20, 19, 1, 129)
	f.Add(20, 20, 1, 129)
	f.Add(0, 0, 0, 128)
	id := checksum([]byte("test"))
	f.Fuzz(func(t *testing.T, size, limit, tail, n int) {
		remaining := limit
		ok := validParts([]pageRef{{Digest: id, Size: size}}, tail, n, 128, 100000, &remaining)
		want := size > 0 && size <= MaxState && size <= limit && tail >= 0 && tail < 128 && n == 128+tail
		if ok != want || ok && remaining != limit-size {
			t.Fatal("remaining", remaining, size, limit, tail, n)
		}
	})
}
