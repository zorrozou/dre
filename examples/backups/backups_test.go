// Standalone extension. Each synthetic page contains a one-byte slot,
// a volume ID and a layout revision. The final four bytes protect the page.
package backups_test

import (
	"context"
	"encoding/binary"
	"hash/crc32"
	"os"
	"path/filepath"
	"testing"

	"github.com/zorrozou/dre/pkg/dre"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type headers struct{ lie bool }

var _ f.BackupProber = headers{}

func (headers) Spec() f.Spec                                     { return f.Spec{Name: "pagecopies", Version: "1"} }
func (headers) Probe(context.Context, f.Volume) (f.Probe, error) { panic("regular probe called") }
func (headers) Open(context.Context, f.Volume, f.Probe) (f.Scanner, error) {
	panic("opened for recovery")
}

func (d headers) ProbeBackups(ctx context.Context, v f.Volume, emit func(f.BackupHeader) error) error {
	m, e := v.Single()
	if e != nil {
		return e
	}
	for i := int64(0); i < m.Size/512; i++ {
		p, ok, e := f.Exact(ctx, m.View, i*512, 512)
		if e != nil {
			return e
		}
		if !ok || int64(p[0]) != i || p[1] < 'A' || p[1] > 'Z' || crc32.ChecksumIEEE(p[:508]) != binary.LittleEndian.Uint32(p[508:]) {
			continue
		}
		if d.lie && i == 2 {
			p[30] ^= 1
		}
		h := f.BackupHeader{VolumeID: string(p[1:2]), Stable: p[1:3], Page: p, Slot: uint64(i), Offset: i * 512, Size: m.Size, BlockSize: 512,
			Fields: map[string]uint64{"revision": uint64(p[2])}}
		if e := emit(h); e != nil {
			return e
		}
		// The caller owns its copies, even if we recycle our workspace.
		clear(h.Fields)
		clear(p)
	}
	return nil
}

func TestIndependentHeaders(t *testing.T) {
	data := make([]byte, 6*512)
	for i, name := range []byte("NAABBN") {
		p := data[i*512:][:512]
		p[0] = byte(i)
		p[1] = name
		p[2] = 1
		if i == 4 {
			p[2] = 2
		}
		binary.LittleEndian.PutUint32(p[508:], crc32.ChecksumIEEE(p[:508]))
	}
	path := filepath.Join(t.TempDir(), "input")
	if e := os.WriteFile(path, data, 0400); e != nil {
		t.Fatal(e)
	}
	for _, lie := range []bool{false, true} {
		e, err := dre.New(headers{lie})
		if err != nil {
			t.Fatal(err)
		}
		p, err := e.Plan(dre.Request{Source: path, Work: t.TempDir(), Drivers: []string{"pagecopies"}, ProbeBackups: true})
		if err != nil {
			t.Fatal(err)
		}
		grant := dre.Grant{PlanID: p.ID}
		r, err := e.Run(t.Context(), p, grant)
		if lie {
			if err == nil || len(r.BackupLayouts) > 0 || r.Summary.BackupSurvey == nil || r.Summary.BackupSurvey.Complete {
				t.Fatal("false proof accepted", err)
			}
			continue
		}
		if err != nil || len(r.BackupLayouts) != 4 || r.Summary.BackupSurvey == nil || !r.Summary.BackupSurvey.Complete ||
			r.Summary.BackupSurvey.Conflicts != 2 || r.Summary.BackupSurvey.Corroborated != 1 || r.Summary.Status != "partial" || len(r.Candidates)+len(r.Receipts) != 0 {
			t.Fatal(err, r)
		}
		for i, want := range []string{"single", "corroborated", "conflict", "conflict"} {
			row := r.BackupLayouts[i]
			if row.Status != want || row.Fields["revision"] == 0 || (row.Primary != nil) != (i == 0) {
				t.Fatal(row)
			}
		}
		if _, err = e.Resume(t.Context(), p, grant); err != nil {
			t.Fatal(err)
		}
	}
}
