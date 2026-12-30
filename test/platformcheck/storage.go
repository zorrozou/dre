package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/zorrozou/dre/internal/job"
	"github.com/zorrozou/dre/pkg/dre"
)

// Only test-supplied images are reconstructed. There is no storage file,
// caller plan, device, member path or output path in the manifest.
type storageSuite struct {
	Format string
	Cases  []storageCase
}
type storageCase struct {
	Key        string
	Members    []member
	Views      []dre.LayerSpec
	Target     string
	Read       dre.Span
	Digest     string
	Answer     reference
	Coverage   dre.Coverage
	Assemblies []dre.Assembly
	LVM        []dre.LVMAssembly
	Reads      map[string]dre.Span
	Gaps       []dre.Span
}
type storageReport struct {
	OS, Arch, Go, SHA256 string
	Cases                []storageObservation
}
type storageObservation struct {
	Key, Status, Digest               string
	Candidates, Delivered             int
	Written, Direct, Rebuilt, Missing int64
	KnownZero                         int64 `json:",omitempty"`
}

const mdKeys = "s02-012 s02-021 s02-102 s02-120 s02-201 s02-210 s04-stale s07-unaligned s08-loss s09-v1 s09-v2 s10-fallback s11-conflict s12-0 s12-1 s12-2 s13-hole s14-dirty s15-01 s15-02 s15-03 s15-04 s15-12 s15-13 s15-14 s15-23 s15-24 s15-34 s16-third s17-near-01 s17-near-02 s17-far-01 s17-far-02 s17-offset-01 s17-offset-02"

func (c storageCase) validMD() bool {
	if len(c.LVM) > 0 || len(c.Reads) > 0 || len(c.Members) < 2 || len(c.Members) > 5 || len(c.Views) != 1 || c.Target != "array" || len(c.Assemblies) != 1 || c.Assemblies[0].View != c.Target || c.Assemblies[0].Length != c.Views[0].Length {
		return false
	}
	v := c.Views[0]
	if v.ID != c.Target || v.Kind != "md" || v.Offset != 0 || v.Chunk != 0 || v.Length <= 0 || v.Length > 1<<20 || v.Length < c.Read.End() || len(v.Inputs) != len(c.Members) || v.NAND != nil || v.UBI != nil || v.LVM != nil || v.QCOW2 != nil {
		return false
	}
	seen := map[string]bool{}
	for _, m := range c.Members {
		if len(m.ID) != 5 || !strings.HasPrefix(m.ID, "leaf") || m.ID[4] < '0' || m.ID[4] > '4' || m.Role != "" || m.Size != 2<<20 || !slices.Contains(v.Inputs, m.ID) || seen[m.ID] {
			return false
		}
		seen[m.ID] = true
	}
	return true
}

const lvmKeys = "s19-linear s20-small s20-large s21-absent s21-solo s22-duplicate s22-pin s23-secondary s23-backup s36-raid s37-cache s34-base s34-prior s38-cow s35-fork s39-external s39-external-lost s40-dropped s40-prior s41-gap"

func (c storageCase) validLVM() bool {
	if len(c.Members) < 2 || len(c.Members) > 3 || len(c.Views) != 1 || c.Target != "target" || len(c.Assemblies) != 0 || len(c.LVM) != 1 {
		return false
	}
	v, a := c.Views[0], c.LVM[0]
	if v.ID != c.Target || v.Kind != "lvm2" || v.Offset != 0 || v.Chunk != 0 || v.Length <= 0 || v.Length > 1<<20 || c.Read.Offset != 0 || v.Length != c.Read.Length || len(v.Inputs) != len(c.Members) || v.NAND != nil || v.UBI != nil || v.MD != nil || v.QCOW2 != nil || v.LVM == nil || a.View != v.ID || a.Length != v.Length || a.LV != v.LVM.LV {
		return false
	}
	l := v.LVM
	switch l.LV {
	case "home", "solo", "base", "prior", "fork":
	default:
		return false
	}
	if l.MappingDigest != "" || l.InventoryDigest != "" || l.ID != "" {
		return false
	}
	if c.Key == "s23-backup" {
		if l.Backup != "disk2" || len(c.Members) != 3 {
			return false
		}
	} else if l.Backup != "" {
		return false
	}
	prefixed := strings.HasPrefix(c.Key, "s19-") || strings.HasPrefix(c.Key, "s20-") || strings.HasPrefix(c.Key, "s21-")
	if prefixed && len(c.Reads) != len(c.Members) || !prefixed && len(c.Reads) > 0 {
		return false
	}
	for i, m := range c.Members {
		if m.ID != "disk"+strconv.Itoa(i) || v.Inputs[len(v.Inputs)-1-i] != m.ID || m.Role != "" {
			return false
		}
		switch {
		case prefixed:
			read, ok := c.Reads[m.ID]
			if !ok || !read.Valid() || read.Offset != int64(171*i+73) || read.Length != 3<<20 || m.Size != read.End()+7 {
				return false
			}
		case l.Backup == m.ID:
			if m.Size <= 0 || m.Size > 1<<16 {
				return false
			}
		case m.Size != 3<<20 && m.Size != 6<<20:
			return false
		}
	}
	return true
}

const stackKeys = "s45-lucene-one s45-lucene-two s45-lucene-parts s45-ext4-one s45-ext4-two s45-ext4-parts s45-ntfs-one s45-ntfs-two s45-ntfs-parts s45-xfs-one s45-xfs-two s45-xfs-parts"

func (c storageCase) validStack() bool {
	if len(c.Members) != 2 || len(c.Views) != 2 || c.Target != "selected" || len(c.Reads) > 0 || len(c.Assemblies) != 1 || len(c.LVM) != 1 || c.Read.Offset != 0 || !c.Read.Valid() {
		return false
	}
	parts := strings.Split(c.Key, "-")
	if len(parts) != 3 || parts[0] != "s45" {
		return false
	}
	var size int64
	switch parts[1] {
	case "lucene":
		size = 4 << 16
	case "ext4":
		size = 48 << 20
	case "ntfs":
		size = 64 << 20
	case "xfs":
		size = 384 << 20
	default:
		return false
	}
	if c.Read.Length != size {
		return false
	}
	v, a := c.Views[0], c.Views[1]
	if v.Kind != "lvm2" || v.ID != c.Target || v.Length != size || v.Offset != 0 || v.Chunk != 0 || !slices.Equal(v.Inputs, []string{"array"}) || v.LVM == nil || *v.LVM != (dre.LVMOptions{LV: "prior"}) || v.MD != nil || v.QCOW2 != nil || v.NAND != nil || v.UBI != nil {
		return false
	}
	if a.Kind != "md" || a.ID != "array" || a.Length <= 0 || a.Length > 12<<20 || a.Offset != 0 || a.Chunk != 0 || a.LVM != nil || a.MD != nil || a.QCOW2 != nil || a.NAND != nil || a.UBI != nil {
		return false
	}
	l, m := c.LVM[0], c.Assemblies[0]
	if l.View != v.ID || l.Length != size || l.LV != "prior" || l.Thin == nil || m.View != a.ID || m.Length != a.Length || m.Level != 5 {
		return false
	}
	data, parity := c.Members[0], c.Members[1]
	if data.ID != "leaf0" && data.ID != "leaf1" || parity.ID != "leaf2" || !slices.Equal(a.Inputs, []string{parity.ID, data.ID}) || len(data.Gaps) != 0 {
		return false
	}
	if data.Size != 8<<20 || parity.Size != 8<<20 || data.Role != "" || parity.Role != "" {
		return false
	}
	switch parts[2] {
	case "one":
		return len(parity.Gaps) == 0 && len(c.Gaps) == 0
	case "two", "parts":
		return len(parity.Gaps) == 1 && parity.Gaps[0].Length == 73 && len(c.Gaps) == 1 && c.Gaps[0].Length == 73
	}
	return false
}

func decodeStorage(z *zip.Reader) ([]storageCase, entries, error) {
	var s storageSuite
	files, err := readManifest(z, "storage.json", &s)
	if err != nil {
		return nil, nil, err
	}
	keys, valid := strings.Fields(mdKeys), storageCase.validMD
	if s.Format == "dre-lvm/1" {
		keys, valid = strings.Fields(lvmKeys), storageCase.validLVM
	} else if s.Format == "dre-thin-stack/1" {
		keys, valid = strings.Fields(stackKeys), storageCase.validStack
	} else if s.Format != "dre-storage/1" {
		return nil, nil, errors.New("unknown storage format")
	}
	if len(s.Cases) != len(keys) {
		return nil, nil, errors.New("storage manifest format or incomplete matrix")
	}
	count := 1
	total := int64(0)
	for i, c := range s.Cases {
		w := c.Answer
		if c.Key != keys[i] || !validPin(c.Digest) || !c.Read.Valid() || c.Coverage.Span != c.Read || w.Algorithm == "" || w.Written < 0 || w.Written > c.Read.Length || w.Status != "completed" && w.Status != "partial" || len(w.Candidates) > 32 || len(w.Receipts) > 256 || !valid(c) {
			return nil, nil, fmt.Errorf("invalid storage case %d", i)
		}
		for j, m := range c.Members {
			f := files[entry(c.Key, j)]
			if f == nil || m.Size < 1 || m.Size > 512<<20 || uint64(m.Size) != f.UncompressedSize64 || !validPin(m.SHA256) {
				return nil, nil, fmt.Errorf("storage member %d/%d", i, j)
			}
			count++
			total += m.Size
			if total > 2<<30 {
				return nil, nil, errors.New("oversized storage pack")
			}
			for _, g := range m.Gaps {
				if !g.Valid() || g.End() > m.Size {
					return nil, nil, errors.New("storage gap outside image")
				}
			}
		}
	}
	if len(files) != count {
		return nil, nil, errors.New("unexpected storage archive entry")
	}
	return s.Cases, files, nil
}

func checkStorage(ctx context.Context, path, pin, work string) (storageReport, error) {
	var empty storageReport
	root, e := filepath.Abs(work)
	if e != nil {
		return empty, e
	}
	info, e := os.Lstat(root)
	if e != nil || !info.IsDir() {
		return empty, errors.New("invalid private workspace")
	}
	file, n, e := sealedFile(path, pin, 128<<20)
	if e != nil {
		return empty, e
	}
	defer file.Close()
	z, e := zip.NewReader(file, n)
	if e != nil {
		return empty, e
	}
	cases, files, e := decodeStorage(z)
	if e != nil {
		return empty, e
	}
	res := storageReport{OS: runtime.GOOS, Arch: runtime.GOARCH, Go: runtime.Version(), SHA256: pin}
	for _, c := range cases {
		if e = ctx.Err(); e != nil {
			return empty, e
		}
		row, e := exerciseStorage(ctx, root, c, files)
		if e != nil {
			return empty, fmt.Errorf("%s: %w", c.Key, e)
		}
		res.Cases = append(res.Cases, row)
	}
	return res, nil
}

func exerciseStorage(ctx context.Context, root string, c storageCase, files entries) (row storageObservation, err error) {
	home, e := os.MkdirTemp(root, "storage-")
	if e != nil {
		return row, e
	}
	defer func() { err = errors.Join(err, os.RemoveAll(home)) }()
	graph := dre.Storage{Views: c.Views, Target: c.Target}
	for i, m := range c.Members {
		path := filepath.Join(home, "member-"+strconv.Itoa(i))
		if e = unpack(files[entry(c.Key, i)], m, path); e != nil {
			return row, e
		}
		graph.Members = append(graph.Members, dre.MemberSpec{ID: m.ID, Path: path, Read: c.Reads[m.ID], Gaps: m.Gaps})
	}
	q := dre.Request{Storage: &graph, Window: 311, Read: c.Read, AllowPartial: true, Work: filepath.Join(home, "work"), Output: filepath.Join(home, "out")}
	switch c.Key {
	case "s13-hole", "s14-dirty":
		// Match one declared 96 KiB test record, including its lost tail.
		q.Rules = []dre.FileRule{{Name: "span", Header: "445245303936", Fixed: 96 << 10}}
	case "s21-absent", "s38-cow", "s41-gap":
		// Known length of the synthetic record, independent of the missing body.
		q.Rules = []dre.FileRule{{Name: "span", Header: "3fd76c17144c7563", Fixed: 4272}}
	default:
		q.Drivers = []string{"lucene"}
	}
	if strings.HasPrefix(c.Key, "s45-") {
		parts := strings.Split(c.Key, "-")
		q.Window = 65521
		q.AllowPartial = parts[2] == "parts"
		q.Drivers = []string{parts[1]}
		if parts[1] == "xfs" {
			q.Drivers = append(q.Drivers, "lucene")
		}
	}
	for _, d := range []string{q.Work, q.Output} {
		if e = os.Mkdir(d, 0700); e != nil {
			return row, e
		}
	}
	p, e := dre.Plan(q)
	if e != nil {
		return row, e
	}
	if p.Algorithm != c.Answer.Algorithm || p.View.Read != q.Read || len(p.Filesystems) != len(c.Answer.Drivers) {
		return row, errors.New("storage algorithm or read window")
	}
	for i, d := range p.Filesystems {
		if d.Name != c.Answer.Drivers[i].Name || d.Version != c.Answer.Drivers[i].Version {
			return row, errors.New("storage filesystem driver")
		}
	}
	g := dre.Grant{PlanID: p.ID}
	r, e := dre.Run(ctx, p, g)
	if e != nil {
		return row, e
	}
	if e = compareStorage(r, c); e != nil {
		return row, e
	}
	resume, e := dre.Resume(ctx, p, g)
	if e != nil {
		return row, e
	}
	if e = compareStorage(resume, c); e != nil {
		return row, fmt.Errorf("resume: %w", e)
	}
	d, e := dre.Diagnose(ctx, q.Work, p.ID, "")
	if e != nil {
		return row, e
	}
	if !d.Finished || d.Written != c.Answer.Written || d.OutputFiles != len(r.Receipts) {
		return row, errors.New("storage checkpoint")
	}
	if e = checkDigest(p, d.Snapshot, c.Digest); e != nil {
		return row, e
	}
	v, e := dre.Verify(ctx, p, g, dre.VerifyOptions{Snapshot: d.Snapshot})
	if e != nil {
		return row, e
	}
	if v.Total != len(r.Receipts) || v.Matched != v.Total || v.MatchedBytes != c.Answer.Written || v.AllVerified != (v.Total != 0) || v.Total == 0 && v.Status != "no_receipts" {
		return row, errors.New("storage output verification")
	}
	for i, m := range graph.Members {
		f, _, e := sealedFile(m.Path, c.Members[i].SHA256, c.Members[i].Size)
		if e != nil {
			return row, e
		}
		if e = f.Close(); e != nil {
			return row, e
		}
	}
	cv := r.Coverage
	return storageObservation{Key: c.Key, Status: r.Summary.Status, Digest: c.Digest, Candidates: len(r.Candidates), Delivered: len(r.Receipts), Written: r.Summary.Written, Direct: cv.Direct, Rebuilt: cv.Rebuilt, Missing: cv.Missing, KnownZero: cv.KnownZero}, nil
}

// The test runner checks the persisted logical bytes and ordered hole
// positions in addition to CLI-visible files. Do not export physical names.
func checkDigest(p dre.PlanSpec, seal, want string) error {
	s, e := job.OpenReview(p.Request.Work, p.WorkObject, p.ID)
	if e != nil {
		return e
	}
	defer s.Close()
	var snapshot string
	st, e := s.LoadWithDigest(p.ID, &snapshot)
	if e != nil {
		return e
	}
	if snapshot != seal || st.Digest != want {
		return errors.New("logical storage digest")
	}
	return nil
}

func sameWire(a, b any) bool {
	x, e := json.Marshal(a)
	y, other := json.Marshal(b)
	return e == nil && other == nil && bytes.Equal(x, y)
}

func compareStorage(r dre.Report, c storageCase) error {
	diff, e := compare(r, c.Answer)
	if e != nil {
		return e
	}
	if diff != 0 {
		return errors.New("unexpected generated filename")
	}
	if !slices.Equal(r.Summary.Gaps, c.Gaps) {
		return errors.New("storage gaps")
	}
	if r.Coverage == nil || !sameWire(r.Coverage, c.Coverage) {
		return errors.New("storage coverage or attribution")
	}
	if len(r.LVMAssemblies) != len(c.LVM) || len(c.LVM) > 0 && !sameWire(r.LVMAssemblies, c.LVM) {
		return errors.New("LVM selection or mapping evidence")
	}
	if len(r.Assemblies) != len(c.Assemblies) || len(c.Assemblies) > 0 && !sameWire(r.Assemblies, c.Assemblies) {
		return errors.New("MD assembly evidence")
	}
	return nil
}
