package filecheck_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"testing"

	fc "github.com/zorrozou/dre/pkg/filecheck"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestUserBoundaries(t *testing.T) {
	h := []byte{0xfe, 0xfd, 0xfc, 0xfb}
	header := "FEFDFCFB"
	field := &fc.RuleLength{Offset: 4, Width: 8, Order: "big", Adjust: 12}
	def := fc.FileRule{Name: "entry", Header: header, Length: field, Min: 12, Max: 4096}
	ctx := t.Context()
	for _, n := range []uint64{0, 1, 4000, 4085, 4096, 1<<63 - 1, 1 << 63, 1<<64 - 1} {
		b := make([]byte, 4096)
		copy(b, h)
		binary.BigEndian.PutUint64(b[4:], n)
		view, e := f.ReaderView("m", "v", bytes.NewReader(b), int64(len(b)), nil)
		if e != nil {
			t.Fatal(e)
		}
		opts := fc.Options{Rules: []fc.FileRule{def}}
		r, e := fc.Scan(ctx, view, opts)
		if e != nil || len(r.Records) != 1 {
			t.Fatal(n, e, r)
		}
		x := r.Records[0]
		if n <= 4084 {
			if x.Grade != "partial" || x.Region.Length != int64(n+12) || x.Driver != "custom-entry" || x.Result != "prefix" {
				t.Fatal(n, x)
			}
		} else if x.Grade != "unverified" || x.Region.Length != 4 {
			t.Fatal(n, x)
		}
		if opts.Rules[0].Header != header || field.Adjust != 12 {
			t.Fatal("input modified")
		}
		c, cancel := context.WithCancel(ctx)
		cancel()
		if _, e = fc.Scan(c, view, opts); !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	}
}

func FuzzRuleScan(fz *testing.F) {
	fz.Add([]byte("fTaF"), uint16(0), byte(0))
	fz.Add([]byte("AAABz#END#"), uint16(8), byte(63))
	fz.Add([]byte("AAABz#END##END#"), uint16(22), byte(8))
	fz.Add(bytes.Repeat([]byte("AAAB"), 64), uint16(128), byte(254))
	fz.Fuzz(func(t *testing.T, body []byte, field uint16, tweak byte) {
		if len(body) > 8192 {
			return
		}
		k := int(tweak % 9)
		// The oracle intentionally uses byte search, not the marker index.
		raw := append(make([]byte, k), []byte("AAAB")...)
		raw = binary.LittleEndian.AppendUint16(raw, field)
		raw = append(raw, body...)
		v, err := f.ReaderView("data", "v", bytes.NewReader(raw), int64(len(raw)), nil)
		if err != nil {
			t.Fatal(err)
		}
		limit := int64(len(raw))
		r := fc.FileRule{Name: "record", Header: "41414142", Offset: int64(k), Min: int64(k + 6), Max: limit}
		n := int64(field) + int64(int8(tweak))
		expected := n >= r.Min && n <= limit
		if tweak&1 == 0 {
			r.Length = &fc.RuleLength{Width: 2, Order: "little", Offset: int64(k + 4), Adjust: int64(int8(tweak))}
		} else {
			r.Footer = "23454e4423"
			r.Min = int64(k + 9)
			if limit < r.Min {
				return
			}
			end := len(raw)
			if i := bytes.Index(raw[k+1:], []byte("AAAB")); i >= 0 {
				end = i + 1
			}
			expected = false
			if end >= int(r.Min) {
				region := raw[k+4 : end]
				first := bytes.Index(region, []byte("#END#"))
				if first >= 0 && first == bytes.LastIndex(region, []byte("#END#")) {
					expected = true
					n = int64(k + 4 + first + 5)
				}
			}
		}
		report, err := fc.Scan(t.Context(), v, fc.Options{Rules: []fc.FileRule{r}, MaxRecords: 4096})
		if err != nil {
			t.Fatal(err)
		}
		if len(report.Records) == 0 || report.Records[0].Region.Offset != 0 {
			t.Fatal(report)
		}
		for _, row := range report.Records {
			if !report.Range.Contains(row.Region) || row.Grade != "partial" && row.Grade != "unverified" {
				t.Fatal(row)
			}
		}
		x := report.Records[0]
		if expected != (x.Grade == "partial") || expected && n != x.Region.Length {
			t.Fatal(n, expected, x)
		}
	})
}
