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
}

const mdKeys = "s02-012 s02-021 s02-102 s02-120 s02-201 s02-210 s04-stale s07-unaligned s08-loss s09-v1 s09-v2 s10-fallback s11-conflict s12-0 s12-1 s12-2 s13-hole s14-dirty s15-01 s15-02 s15-03 s15-04 s15-12 s15-13 s15-14 s15-23 s15-24 s15-34 s16-third s17-near-01 s17-near-02 s17-far-01 s17-far-02 s17-offset-01 s17-offset-02"

func (c storageCase) validMD() bool {
	if len(c.Members) < 2 || len(c.Members) > 5 || len(c.Views) != 1 || c.Target != "array" || len(c.Assemblies) != 1 || c.Assemblies[0].View != c.Target || c.Assemblies[0].Length != c.Views[0].Length {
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

func decodeStorage(z *zip.Reader) ([]storageCase, entries, error) {
	var s storageSuite
	files, err := readManifest(z, "storage.json", &s)
	if err != nil {
		return nil, nil, err
	}
	keys := strings.Fields(mdKeys)
	if s.Format != "dre-storage/1" || len(s.Cases) != len(keys) {
		return nil, nil, errors.New("storage manifest format or incomplete matrix")
	}
	count := 1
	total := int64(0)
	for i, c := range s.Cases {
		w := c.Answer
		if c.Key != keys[i] || !validPin(c.Digest) || !c.Read.Valid() || c.Coverage.Span != c.Read || w.Algorithm == "" || w.Written < 0 || w.Written > c.Read.Length || w.Status != "completed" && w.Status != "partial" || len(w.Candidates) > 32 || len(w.Receipts) > 256 || !c.validMD() {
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
		graph.Members = append(graph.Members, dre.MemberSpec{ID: m.ID, Path: path, Gaps: m.Gaps})
	}
	q := dre.Request{Storage: &graph, Window: 311, Read: c.Read, AllowPartial: true, Work: filepath.Join(home, "work"), Output: filepath.Join(home, "out")}
	if c.Key == "s13-hole" || c.Key == "s14-dirty" {
		// Match one declared 96 KiB test record, including its lost tail.
		q.Rules = []dre.FileRule{{Name: "span", Header: "445245303936", Fixed: 96 << 10}}
	} else {
		q.Drivers = []string{"lucene"}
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
	if p.Algorithm != c.Answer.Algorithm || p.View.Read != q.Read || len(p.Filesystems) != 0 {
		return row, errors.New("storage algorithm or read window")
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
	return storageObservation{Key: c.Key, Status: r.Summary.Status, Digest: c.Digest, Candidates: len(r.Candidates), Delivered: len(r.Receipts), Written: r.Summary.Written, Direct: cv.Direct, Rebuilt: cv.Rebuilt, Missing: cv.Missing}, nil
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
	if !sameWire(r.Assemblies, c.Assemblies) {
		return errors.New("MD assembly evidence")
	}
	return nil
}
