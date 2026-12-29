package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zorrozou/dre/pkg/dre"
)

func TestCompareProjection(t *testing.T) {
	// The original filename is evidence. The host's output filename is separate.
	report := func() dre.Report {
		var r dre.Report
		e := json.Unmarshal([]byte(`{
 "summary":{"status":"partial","written":3,"delivered":1},
 "candidates":[{"id":"c","file":{"key":{"volume":"vol","object":"1","stream":"s","generation":"2"},"links":[{"path":"folder/source","proven":true}]},
 "grade":"partial","content":[{"state":"missing","offset":0,"length":2},{"state":"data","offset":2,"length":3}],"evidence":[{"check":"source","result":"unknown"}]}],
 "receipts":[{"file":"name","candidate_id":"c","logical":{"offset":2,"length":3},"sha256":"digest","verified":true}]}`), &r)
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	original := report()
	w := reference{Status: "partial", Written: 3, Candidates: original.Candidates, Receipts: original.Receipts}
	a := report()
	if n, e := compare(a, w); e != nil || n != 0 {
		t.Fatal(n, e)
	}
	a.Receipts[0].File = "other"
	if n, e := compare(a, w); e != nil || n != 1 {
		t.Fatal(n, e)
	}
	for i, change := range []func(*dre.Report){
		func(r *dre.Report) { r.Summary.Status = "completed" },
		func(r *dre.Report) { r.Summary.Delivered = 0 },
		func(r *dre.Report) { r.Summary.Written++ },
		func(r *dre.Report) { r.Candidates = nil },
		func(r *dre.Report) { r.Candidates[0].File.Key.Generation = "3" },
		func(r *dre.Report) { r.Candidates[0].File.Key.Stream = "other" },
		func(r *dre.Report) { r.Candidates[0].File.Links[0].Path = "folder/other" },
		func(r *dre.Report) { r.Candidates[0].File.Links[0].Proven = false },
		func(r *dre.Report) { r.Candidates[0].Grade = "mapped" },
		func(r *dre.Report) { r.Candidates[0].Content[0].State = "known_zero" },
		func(r *dre.Report) { r.Candidates[0].Content[0].Length++ },
		func(r *dre.Report) { r.Candidates[0].Evidence[0].Result = "matched" },
		func(r *dre.Report) { r.Receipts = nil },
		func(r *dre.Report) { r.Receipts[0].CandidateID = "wrong" },
		func(r *dre.Report) { r.Receipts[0].Logical.Offset++ },
		func(r *dre.Report) { r.Receipts[0].SHA256 = "other" },
		func(r *dre.Report) { r.Receipts[0].Verified = false },
	} {
		r := report()
		change(&r)
		if _, e := compare(r, w); e == nil {
			t.Errorf("difference %d accepted", i)
		}
	}
}

func TestArchiveShape(t *testing.T) {
	info, e := dre.Describe()
	if e != nil {
		t.Fatal(e)
	}
	var drivers []string
	for _, v := range info {
		if v.Kind == "filesystem" {
			drivers = append(drivers, v.Name)
		}
	}
	slices.Sort(drivers)
	makeIndex := func() bundle {
		b := bundle{Format: "dre-fs05/1"}
		for _, d := range drivers {
			ref := reference{Status: "partial", Candidates: []dre.Candidate{{ID: "c"}}, Receipts: []dre.Receipt{{CandidateID: "c"}}}
			m := member{ID: "data", SHA256: strings.Repeat("a", 64), Size: 1, Gaps: []dre.Span{{Length: 1}}}
			b.Cases = append(b.Cases, sample{Driver: d, Members: []member{m}, Full: ref, Loss: ref})
		}
		return b
	}
	test := func(b bundle, extra string) error {
		var buf bytes.Buffer
		z := zip.NewWriter(&buf)
		put := func(n string, data []byte) {
			h, e := z.Create(n)
			if e != nil {
				t.Fatal(e)
			}
			if _, e = h.Write(data); e != nil {
				t.Fatal(e)
			}
		}
		for _, d := range drivers {
			put(entry(d, 0), []byte{42})
		}
		doc, e := json.Marshal(b)
		if e != nil {
			t.Fatal(e)
		}
		put("cases.json", doc)
		if extra != "" {
			put(extra, doc)
		}
		if e = z.Close(); e != nil {
			t.Fatal(e)
		}
		r, e := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
		if e != nil {
			return e
		}
		_, _, e = decode(r)
		return e
	}
	if e = test(makeIndex(), ""); e != nil {
		t.Fatal(e)
	}
	for _, extra := range []string{"cases.json", "unlisted", "../path"} {
		if e = test(makeIndex(), extra); e == nil {
			t.Error(extra)
		}
	}
	for i, change := range []func(*bundle){
		func(b *bundle) { b.Format = "other" },
		func(b *bundle) { b.Cases = b.Cases[:1] },
		func(b *bundle) { b.Cases[1].Driver = b.Cases[0].Driver },
		func(b *bundle) { b.Cases[0].Full.Receipts = nil },
		func(b *bundle) { b.Cases[0].Loss.Status = "completed" },
		func(b *bundle) { b.Cases[0].Members = nil },
		func(b *bundle) { b.Cases[0].Members[0].SHA256 = "lost" },
		func(b *bundle) { b.Cases[0].Members[0].Size = 1 << 30 },
		func(b *bundle) { b.Cases[0].Members[0].Size = 2 },
		func(b *bundle) { b.Cases[0].Members[0].Gaps = nil },
	} {
		b := makeIndex()
		change(&b)
		if test(b, "") == nil {
			t.Errorf("invalid shape %d", i)
		}
	}
}

func TestUnpackBounded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fixture")
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	h, e := z.Create("image")
	if e != nil {
		t.Fatal(e)
	}
	data := []byte("only for a disposable test")
	if _, e = h.Write(data); e != nil {
		t.Fatal(e)
	}
	if e = z.Close(); e != nil {
		t.Fatal(e)
	}
	r, e := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if e != nil {
		t.Fatal(e)
	}
	m := member{Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
	if e = unpack(r.File[0], m, path); e != nil {
		t.Fatal(e)
	}
	if unpack(r.File[0], m, path) == nil {
		t.Fatal("replaced existing image")
	}
	v, e := os.ReadFile(path)
	if e != nil || !bytes.Equal(v, data) {
		t.Fatal("wrong output")
	}
	m.Size--
	if unpack(r.File[0], m, path+"-short") == nil {
		t.Fatal("accepted truncated member")
	}
	m.Size++
	m.SHA256 = strings.Repeat("0", 64)
	if unpack(r.File[0], m, path+"-changed") == nil {
		t.Fatal("accepted wrong digest")
	}
}

func TestViewBoundIdentity(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "flash")
	data := make([]byte, 65536)
	if e := os.WriteFile(path, data, 0600); e != nil {
		t.Fatal(e)
	}
	p := dre.PlanSpec{View: dre.ViewDescriptor{ID: "data", Version: "new", Read: dre.Span{Length: 65536}}}
	p.Request.Storage = &dre.Storage{Members: []dre.MemberSpec{{ID: "data", Path: path}}}
	build := func(version string) reference {
		view := p.View
		view.Version = version
		k := dre.FileKey{Object: "3", Generation: "2",
			Volume: fmt.Sprintf("jffs2-%x", sha256.Sum256([]byte("data/"+version+"/65536/000000000000000000000000")))}
		b, _ := json.Marshal(k)
		id := fmt.Sprintf("jffs2-%x", sha256.Sum256(b))
		return reference{View: view, Candidates: []dre.Candidate{{ID: id, File: &dre.Object{Key: k}}},
			Receipts: []dre.Receipt{{CandidateID: id, File: "DRE-sample+" + id + ".bin"}}}
	}
	want := build("new")
	v := build("old")
	if e := bindFlash(&v, p); e != nil || v.Candidates[0].ID != want.Candidates[0].ID || v.Candidates[0].File.Key != want.Candidates[0].File.Key || !slices.Equal(v.Receipts, want.Receipts) {
		t.Fatal("wrong mapping", e)
	}
	for i, change := range []func(*reference){
		func(r *reference) { r.View.Version = "other" },
		func(r *reference) { r.View.Read.Length++ },
		func(r *reference) { r.Candidates[0].File.Key.Generation = "changed" },
		func(r *reference) { r.Candidates[0].ID = "unrelated" },
		func(r *reference) { r.Candidates = append(r.Candidates, r.Candidates[0]) },
		func(r *reference) { r.Receipts[0].CandidateID = "unrelated" },
	} {
		r := build("old")
		change(&r)
		if bindFlash(&r, p) == nil {
			t.Errorf("wrong view case %d", i)
		}
	}
}
