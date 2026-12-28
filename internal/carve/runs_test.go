package carve_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/zorrozou/dre/internal/carve"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
)

func TestBlockCheckpoints(t *testing.T) {
	raw := make([]byte, 1035)
	for _, start := range []int{11, 523} {
		copy(raw[start:], []byte("{\"status\":\"example for a block\"}\n"))
	}
	grant := c.Span{Offset: 11, Length: 1024}
	q := c.Request{Read: grant, MaxRecord: 1024, TextBlockSize: 512}
	formats, err := driver.Select([]string{"text", "gzip"})
	if err != nil {
		t.Fatal(err)
	}
	v, err := content.NewSource(bytes.NewReader(raw), "src", c.ViewDescriptor{ID: "one", Read: grant}, nil, 3, 0)
	if err != nil {
		t.Fatal(err)
	}
	var m carve.Markers
	if e := m.Extend(t.Context(), v, c.Span{Offset: 11, Length: 511}, 5, q, formats...); !errors.Is(e, c.ErrRange) || v.ReadBytes() != 0 {
		t.Fatal(e, v.ReadBytes())
	}
	if e := m.Extend(t.Context(), v, c.Span{Offset: 11, Length: 512}, 1, q, formats...); e != nil {
		t.Fatal(e)
	}
	body, err := json.Marshal(m)
	if err != nil || bytes.Contains(body, []byte("example")) {
		t.Fatal(err)
	}
	var after carve.Markers
	if e := json.Unmarshal(body, &after); e != nil {
		t.Fatal(e)
	}
	if e := after.Extend(t.Context(), v, c.Span{Offset: 523, Length: 512}, 0, q, formats...); e != nil {
		t.Fatal(e)
	}
	if after.Count() != 1 || after.CheckRuns(formats, q, grant.End()) != nil {
		t.Fatal(after)
	}
	a := carve.NewEvaluator(v, q, formats, after)
	name, off, matched, e := a.Check(t.Context(), 0)
	if e != nil || off != 11 || name != "text" || len(matched) != 1 || matched[0].End != grant.End() || matched[0].Codec != "json" || matched[0].Bounded() {
		t.Fatal(matched, e)
	}
	// Every run is checked again. A changed classification and a newly
	// missing byte must not be accepted solely on saved coordinates.
	for _, gaps := range [][]c.Span{nil, {{Offset: 524, Length: 1}}} {
		copyRaw := bytes.Clone(raw)
		if len(gaps) == 0 {
			clear(copyRaw[523:])
		}
		changed, err := content.NewSource(bytes.NewReader(copyRaw), "src", v.Descriptor(), gaps, 11, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, _, _, err = carve.NewEvaluator(changed, q, formats, after).Check(t.Context(), 0)
		if !errors.Is(err, c.ErrCorrupt) {
			t.Fatal(err)
		}
	}
	if after.CheckRuns(formats, q, 523) == nil {
		t.Fatal("run past cursor")
	}
	for _, fake := range [][]carve.Run{
		nil, {{End: 11, Kind: "json"}}, {{End: 712, Kind: "json"}}, {{End: 1036, Kind: "json"}},
		{{End: 1035, Kind: "unknown"}}, {{End: 1035, Kind: "plain"}}, {{End: 1035}},
	} {
		after.Groups[1].Runs = fake
		if after.CheckRuns(formats, q, grant.End()) == nil {
			t.Fatal(fake)
		}
	}
	q.MaxRecord = 512
	if e := m.Extend(t.Context(), v, c.Span{Offset: 523, Length: 512}, 0, q, formats...); !errors.Is(e, c.ErrBudget) || m.Count() != 1 {
		t.Fatal(m, e)
	}
}

func FuzzBlockRuns(f *testing.F) {
	f.Add([]byte{1, 1, 2, 2, 0, 1, 1, 2, 0}, uint16(0), byte(1), uint16(0), byte(0), byte(0))
	f.Add([]byte{1, 1, 1, 1, 2, 1, 2, 0, 1, 0, 2}, uint16(113), byte(3), uint16(1025), byte(151), byte(18))
	f.Fuzz(func(t *testing.T, modes []byte, window uint16, band byte, hole uint16, width, clip byte) {
		if len(modes) < 1 || len(modes) > 24 {
			return
		}
		size := len(modes)*512 - int(clip)
		origin := int64(17)
		data := make([]byte, int(origin)+size)
		w := c.Span{Offset: origin, Length: int64(size)}
		q := c.Request{Read: w, MaxRecord: int64(int(band)%9+1)*512 + 9, TextBlockSize: 512}
		var gaps []c.Span
		if hole != 0 {
			pos := w.Offset + int64(hole)%w.Length
			gaps = []c.Span{{Offset: pos, Length: min(w.End()-pos, int64(width)*9+1)}}
		}
		var want carve.Group
		want.Name = "text"
		for i, mode := range modes {
			pos := origin + int64(i)*512
			end := min(pos+512, w.End())
			kind := ""
			switch mode % 3 {
			case 1:
				copy(data[pos:], []byte("{\"title\":\"a sample file in this grid\"}\n"))
				kind = "json"
			case 2:
				copy(data[pos:], []byte("A_COLUMN=birds\nB_ITEM=paper\nC_SIZE=10\n"))
				kind = "dotenv"
			default:
				continue
			}
			if len(gaps) > 0 && gaps[0].Offset < end && gaps[0].End() > pos {
				continue
			}
			n := len(want.Runs)
			if n > 0 && want.Runs[n-1].End == pos && want.Runs[n-1].Kind == kind && i%(int(band)%9+1) != 0 {
				want.Runs[n-1].End = end
			} else {
				want.Headers = append(want.Headers, pos)
				want.Runs = append(want.Runs, carve.Run{End: end, Kind: kind})
			}
		}
		v, err := content.NewSource(bytes.NewReader(data), "src", c.ViewDescriptor{ID: "v", Read: w}, gaps, int64(window%1301)+1, 0)
		if err != nil {
			t.Fatal(err)
		}
		ds, err := driver.Select([]string{"text"})
		if err != nil {
			t.Fatal(err)
		}
		var got carve.Markers
		for pos := origin; pos < w.End(); {
			n := min(w.End()-pos, (int64(width)%7+1)*512)
			if err := got.Extend(t.Context(), v, c.Span{Offset: pos, Length: n}, len(want.Runs)-got.Count(), q, ds...); err != nil {
				t.Fatal(err)
			}
			pos += n
		}
		if !reflect.DeepEqual(got.Groups, []carve.Group{want}) || !reflect.DeepEqual(got.Gaps, gaps) || got.CheckRuns(ds, q, w.End()) != nil {
			t.Fatal(got, want, gaps)
		}
	})
}
