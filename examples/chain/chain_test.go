package chain_test

import (
	"bytes"
	"context"
	"errors"
	"testing"

	c "github.com/zorrozou/dre/pkg/cluster"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// FAT12-like example: entry 341 straddles a 512-byte sector. The driver
// supplies the terminal interpretation and never guesses the next cluster.
func TestChain(t *testing.T) {
	const unit = 512
	g := c.Grid{First: 2, Unit: unit, Area: f.Span{Offset: 1024, Length: 340 * unit}}
	disk := make([]byte, g.Area.End())
	disk[511], disk[512] = 0x20, 0
	disk[3], disk[4] = 0xff, 0x0f
	copy(disk[g.Area.End()-4:], "left")
	copy(disk[1024:], "right")
	for _, missing := range []bool{false, true} {
		var gaps []f.Span
		if missing {
			gaps = []f.Span{{Offset: 512, Length: 1}}
		}
		src, err := f.ReaderView("data", "v1", bytes.NewReader(disk), int64(len(disk)), gaps)
		if err != nil {
			t.Fatal(err)
		}
		fat, err := c.NewTable(src, f.Span{Length: 1024}, 12, c.LSB0)
		if err != nil {
			t.Fatal(err)
		}
		entry := func(ctx context.Context, id uint64) (c.Link, error) {
			n, err := fat.At(ctx, id)
			if err != nil {
				return c.Link{}, err
			}
			switch {
			case n >= 0xff8:
				return c.Link{Status: c.End}, nil
			case n < 2 || n >= 0xff0:
				return c.Link{Status: c.Reserved}, nil
			default:
				return c.Link{Status: c.Next, Target: n}, nil
			}
		}
		var parts []c.Segment
		stop, err := g.Walk(t.Context(), 341, 2, entry, func(s c.Step) error {
			// This toy directory independently proves the first cluster.
			parts = append(parts, c.Segment{First: s.ID, Count: 1, State: f.Data})
			return nil
		})
		if err != nil || missing != (stop.Status == c.Gap) || !missing && stop.Status != c.End {
			t.Fatal(stop, err)
		}
		runs, err := g.Map("data", 520, 517, parts)
		if err != nil {
			t.Fatal(err)
		}
		v, err := f.NewVolume("toy", "v1", []f.Member{{ID: "data", Role: "data", Version: "v1", Size: int64(len(disk)), View: src}})
		if err != nil {
			t.Fatal(err)
		}
		view, err := v.Map("file", 520, runs)
		if err != nil {
			t.Fatal(err)
		}
		got, ok, err := f.Exact(t.Context(), view, 508, 12)
		if err != nil || ok == missing || ok && string(got) != "leftright\x00\x00\x00" {
			t.Fatal(err, ok, got)
		}
		if missing {
			if _, e := fat.At(t.Context(), 341); !errors.Is(e, f.ErrGap) {
				t.Fatal(e)
			}
			if len(runs) != 3 || runs[1].State != f.Missing || runs[1].Length != 5 || runs[2].State != f.Zero {
				t.Fatal(runs)
			}
		}
	}
}
