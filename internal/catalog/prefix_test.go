package catalog

import (
	"errors"
	"math"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func TestPrefixArithmetic(t *testing.T) {
	const units = math.MaxInt64 / 4096
	f := &c.CarveFilter{MaxFileBlocks: units, BlockSize: 4096}
	const last = units * 4096
	if f.PrefixFor(math.MaxInt64) != last || f.PrefixFor(last) != 0 || f.PrefixFor(last-1) != 0 {
		t.Fatal("last block")
	}
	f.MaxFileBlocks++
	if f.ValidBlockLimits() {
		t.Fatal("overflow")
	}
	f.MaxFileBlocks = 1
	x := &c.Candidate{Region: c.Span{Length: 8192}, Readable: 8192, Disposition: "fragments", Grade: "partial", PrefixLimit: &c.PrefixLimit{Bytes: 4096, Eligible: 4096, OriginalGrade: "verified"}, Content: []c.Extent{{Span: c.Span{Length: 8192}, State: c.Data}}}
	if !ValidPrefix(f, x) {
		t.Fatal("rejected eligible prefix")
	}
	x.Grade = "verified"
	if ValidPrefix(f, x) || x.CarvedWhole() {
		t.Fatal("prefix treated as whole")
	}
	x.Grade = "partial"
	for _, bad := range []c.Span{{Offset: 1, Length: 8191}, {Length: 4096}, {Length: 8193}, {Length: -1}, {Offset: 1, Length: math.MaxInt64}} {
		x.Content[0].Span = bad
		if _, _, err := PrefixCoverage(x); !errors.Is(err, c.ErrCorrupt) {
			t.Fatalf("accepted %+v", bad)
		}
	}
}

func FuzzPrefixCoverage(f *testing.F) {
	f.Add(uint64(0), uint8(9))
	f.Add(uint64(0xffffffffffffffff), uint8(0))
	f.Add(uint64(0x13579bdf2468ace), uint8(62))
	f.Fuzz(func(t *testing.T, mask uint64, cut uint8) {
		n := int64(cut%63) + 1
		x := &c.Candidate{Region: c.Span{Length: 64}, PrefixLimit: &c.PrefixLimit{Bytes: n}}
		var expected int64
		for i := int64(0); i < 64; i++ {
			st := c.Missing
			if mask&(1<<i) != 0 {
				st = c.Data
				x.Readable++
				if i < n {
					expected++
				}
			}
			x.Content = append(x.Content, c.Extent{State: st, Span: c.Span{Offset: i, Length: 1}})
		}
		a, count, err := PrefixCoverage(x)
		if err != nil || count != expected {
			t.Fatal(count, expected, err)
		}
		var prior int64 = -1
		var result uint64
		for _, v := range a {
			if !v.Valid() || v.Offset <= prior || v.End() > n {
				t.Fatal(a)
			}
			for i := v.Offset; i < v.End(); i++ {
				result |= 1 << i
			}
			prior = v.End()
		}
		if result != mask&(uint64(1)<<n-1) {
			t.Fatal("missing data filled")
		}
	})
}
