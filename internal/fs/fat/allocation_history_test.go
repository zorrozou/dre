package fat

import (
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

func TestHistoryFSInfo(t *testing.T) {
	b := make([]byte, 512)
	le.PutUint32(b, 0x41615252)
	le.PutUint32(b[484:], 0x61417272)
	le.PutUint32(b[508:], 0xaa550000)
	for _, tt := range []struct {
		free, next uint32
		ok         bool
	}{
		{10, 2, true}, {10, 11, true}, {11, 2, false}, {10, 12, false}, {10, 1, false}, {0, 0, false}, {0, 2, true}, {0xffffffff, 0xffffffff, true},
	} {
		le.PutUint32(b[488:], tt.free)
		le.PutUint32(b[492:], tt.next)
		if got := fsInfo(b, 10); got != tt.ok {
			t.Fatal(tt)
		}
	}
	for _, i := range []int{0, 484, 508} {
		b[i] ^= 1
		if fsInfo(b, 10) {
			t.Fatal(i)
		}
		b[i] ^= 1
	}
	if fsInfo(b[:511], 10) {
		t.Fatal("truncated")
	}
}
func TestFAT12HistoryUnavailable(t *testing.T) {
	v := asVolume(t, tiny12())
	q := u.Query{Member: "data", Span: f.Span{Offset: 37, Length: 31}}
	r, e := u.Inspect(t.Context(), Driver{}, v, q, true, 10)
	if e != nil || r.Status != "partial" || r.Occupied != q.Length || r.Unknown != 0 || len(r.Segments) != 1 || !r.Segments[0].Unconfirmed {
		t.Fatal(r, e)
	}
}
