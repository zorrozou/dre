// Package blockprobe uses a made-up format for self-contained pages.
// This source imports only DRE public APIs and the standard library.
package blockprobe_test

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash/crc32"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zorrozou/dre/pkg/dre"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type records struct{ badProof bool }

var _ f.BlockProber = records{}

func (records) Spec() f.Spec        { return f.Spec{Name: "recordpages", Version: "1"} }
func (records) BlockSizes() []int64 { return []int64{4096, 1024} }

// The survey must not run normal volume discovery or recovery.
func (records) Probe(context.Context, f.Volume) (f.Probe, error)           { return f.Probe{}, f.ErrCorrupt }
func (records) Open(context.Context, f.Volume, f.Probe) (f.Scanner, error) { return nil, f.ErrCorrupt }
func (r records) ProbeBlocks(ctx context.Context, v f.Volume, q f.BlockOptions) ([]f.BlockEvidence, error) {
	source, e := v.Single()
	if e != nil {
		return nil, e
	}
	info := map[int64]*f.BlockEvidence{}
	for _, n := range q.Sizes {
		info[n] = &f.BlockEvidence{BlockSize: n, Basis: "independent size field and complete page CRC32"}
	}
	remaining := q.MaxCandidates
	stats, e := f.WalkPages(ctx, source.View, f.Span{Length: source.Size}, f.PagePlan{Sizes: q.Sizes, Marker: []byte("TEST"), MaxHits: 4096}, func(p f.PageCandidate) error {
		row := info[p.Length]
		if int64(binary.LittleEndian.Uint32(p.Bytes[4:])) != p.Length {
			return nil
		}
		row.Pages++
		row.Roots++
		if p.Length > q.MaxRecord {
			row.Limited++
			return nil
		}
		row.CheckedBytes += p.Length
		if crc32.ChecksumIEEE(p.Bytes[:p.Length-4]) != binary.LittleEndian.Uint32(p.Bytes[p.Length-4:]) {
			row.Rejected++
			return nil
		}
		if remaining == 0 {
			return f.ErrBudget
		}
		remaining--
		row.CheckedRoots++
		row.Hits++
		if len(row.Examples) < 8 {
			h := sha256.Sum256(p.Bytes)
			sample := f.BlockExample{Offset: p.Offset, PageSHA256: hex.EncodeToString(h[:])}
			if r.badProof {
				sample.PageSHA256 = strings.Repeat("0", 64)
			}
			row.Examples = append(row.Examples, sample)
		}
		return nil
	})
	if e != nil {
		return nil, e
	}
	var out []f.BlockEvidence
	for _, s := range stats {
		row := info[s.Size]
		row.ReadablePages, row.MissingPages, row.TrailingBytes, row.Markers = s.Readable, s.Missing, s.Trailing, s.Hits
		out = append(out, *row)
	}
	return out, nil
}

func TestProbeWithoutRecovery(t *testing.T) {
	data := make([]byte, 8192)
	page := data[4096:]
	copy(page, "TEST")
	binary.LittleEndian.PutUint32(page[4:], 4096)
	binary.LittleEndian.PutUint32(page[4092:], crc32.ChecksumIEEE(page[:4092]))
	path := filepath.Join(t.TempDir(), "source")
	if e := os.WriteFile(path, data, 0400); e != nil {
		t.Fatal(e)
	}
	for _, bad := range []bool{false, true} {
		engine, e := dre.New(records{badProof: bad})
		if e != nil {
			t.Fatal(e)
		}
		options := []int64{4096, 1024}
		q := dre.Request{Source: path, Work: t.TempDir(), Drivers: []string{"recordpages"}, ProbeBlockSizes: options}
		p, e := engine.Plan(q)
		if e != nil {
			t.Fatal(e)
		}
		options[0] = 512
		if !slices.Equal(p.Request.ProbeBlockSizes, []int64{1024, 4096}) {
			t.Fatal(p.Request.ProbeBlockSizes)
		}
		grant := dre.Grant{PlanID: p.ID}
		r, e := engine.Run(t.Context(), p, grant)
		if bad {
			if e == nil || r.Summary.BlockProbe == nil || r.Summary.BlockProbe.Selected != 0 {
				t.Fatal(e, r)
			}
			continue
		}
		if e != nil || r.Summary.BlockProbe.Selected != 4096 || len(r.Receipts) != 0 || len(r.Candidates) != 0 {
			t.Fatal(e, r)
		}
		if len(r.BlockSizes) != 2 || r.BlockSizes[0].Markers != 1 || r.BlockSizes[0].Hits != 0 || r.BlockSizes[1].Hits != 1 {
			t.Fatal(r.BlockSizes)
		}
		if _, e = engine.Resume(t.Context(), p, grant); e != nil {
			t.Fatal(e)
		}
	}
}
