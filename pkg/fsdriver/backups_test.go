package fsdriver

import (
	"bytes"
	"context"
	"errors"
	"math"
	"strings"
	"testing"
)

type surveyTestDriver struct {
	Driver
	pages []BackupHeader
	after func()
	err   error
}

func (d surveyTestDriver) ProbeBackups(_ context.Context, _ Volume, emit func(BackupHeader) error) error {
	for _, p := range d.pages {
		_ = emit(p)
	} // deliberately swallow failures
	if d.after != nil {
		d.after()
	}
	return d.err
}
func surveyTestVolume(t *testing.T) Volume {
	t.Helper()
	data := make([]byte, 4096)
	view, e := ReaderView("disk", "1", bytes.NewReader(data), 4096, []Span{{Offset: 3500, Length: 2}})
	if e != nil {
		t.Fatal(e)
	}
	v, e := NewVolume("disk", "1", []Member{{ID: "disk", Role: "data", Size: 4096, Version: "1", View: view}})
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func surveyTestPage(slot uint64, offset int64) BackupHeader {
	return BackupHeader{Offset: offset, Slot: slot, Size: 4096, BlockSize: 512, VolumeID: "test", Fields: map[string]uint64{"version": 1},
		Stable: []byte("test/1"), Page: make([]byte, 512)}
}

func TestSurveyRejects(t *testing.T) {
	v := surveyTestVolume(t)
	for i, change := range []func(*BackupHeader){
		func(p *BackupHeader) { p.Offset = math.MaxInt64 }, func(p *BackupHeader) { p.Offset = -1 },
		func(p *BackupHeader) { p.Offset = 100 }, func(p *BackupHeader) { p.Offset = 3072 },
		func(p *BackupHeader) { p.Page = nil }, func(p *BackupHeader) { p.Page[44] = 1 },
		func(p *BackupHeader) { p.Slot = 1 }, func(p *BackupHeader) { p.Size = 8192 },
		func(p *BackupHeader) { p.Size = 512 }, func(p *BackupHeader) { p.Size = 4095 },
		func(p *BackupHeader) { p.BlockSize = 0 }, func(p *BackupHeader) { p.BlockSize = 1024 },
		func(p *BackupHeader) { p.VolumeID = "" }, func(p *BackupHeader) { p.VolumeID = "\n" },
		func(p *BackupHeader) { p.VolumeID = strings.Repeat("a", 257) },
		func(p *BackupHeader) { p.Stable = nil }, func(p *BackupHeader) { p.Stable = make([]byte, (1<<20)+1) },
		func(p *BackupHeader) { p.Fields["key with spaces"] = 0 }, func(p *BackupHeader) { p.Fields["version"] = 2 },
	} {
		a, b := surveyTestPage(1, 0), surveyTestPage(2, 1024)
		change(&b)
		d := surveyTestDriver{pages: []BackupHeader{a, b}}
		if rows, e := SurveyBackups(t.Context(), d, v, 2); e == nil || rows != nil {
			t.Fatal(i, e, rows)
		}
	}
	a, b := surveyTestPage(0, 0), surveyTestPage(2, 1024)
	d := surveyTestDriver{pages: []BackupHeader{a, b}}
	if rows, e := SurveyBackups(t.Context(), d, v, 1); !errors.Is(e, ErrBudget) || rows != nil {
		t.Fatal(e, rows)
	}
	d.err = ErrGap
	if rows, e := SurveyBackups(t.Context(), d, v, 2); !errors.Is(e, ErrGap) || rows != nil {
		t.Fatal(e, rows)
	}
	d.err = nil
	ctx, cancel := context.WithCancel(t.Context())
	d.after = cancel
	for range 2 {
		if rows, e := SurveyBackups(ctx, d, v, 2); !errors.Is(e, context.Canceled) || rows != nil {
			t.Fatal(e, rows)
		}
	}
	d.after = nil
	d.pages[1].Slot = 0
	d.pages[1].VolumeID = "other"
	if rows, e := SurveyBackups(t.Context(), d, v, 2); !errors.Is(e, ErrCorrupt) || rows != nil {
		t.Fatal(e, rows)
	}
}

func FuzzBackupSurvey(fz *testing.F) {
	fz.Add([]byte{0, 1, 1, 2, 1, 1, 4, 1, 1})
	fz.Add([]byte{1, 1, 3, 2, 1, 3, 3, 1, 4, 4, 1, 4})
	fz.Fuzz(func(t *testing.T, data []byte) {
		v := surveyTestVolume(t)
		d := surveyTestDriver{}
		for i := 0; i < min(8, len(data)/3); i++ {
			h := surveyTestPage(uint64(data[3*i]), int64(i*512))
			h.VolumeID = string('A' + rune(data[3*i+1]%3))
			h.Stable = []byte{data[3*i+2]}
			d.pages = append(d.pages, h)
		}
		rows, e := SurveyBackups(t.Context(), d, v, 8)
		if e != nil {
			if rows != nil {
				t.Fatal(rows)
			}
			return
		}
		seen := make(map[string]int)
		total := 0
		for _, r := range rows {
			seen[r.VolumeID]++
		}
		for _, r := range rows {
			if (seen[r.VolumeID] > 1) != (r.Status == "conflict") || (r.Status == "corroborated") != (len(r.Copies) > 1 && seen[r.VolumeID] == 1) {
				t.Fatal(r)
			}
			if r.Primary != nil {
				total++
				if r.Primary.Slot != 0 {
					t.Fatal(r.Primary)
				}
			}
			slots := map[uint64]bool{0: true}
			for _, p := range r.Copies {
				if slots[p.Slot] || p.Span.Contains(Span{Offset: 3500, Length: 1}) {
					t.Fatal(p)
				}
				slots[p.Slot] = true
				total++
			}
		}
		if total != len(d.pages) {
			t.Fatal(total, len(d.pages))
		}
	})
}
