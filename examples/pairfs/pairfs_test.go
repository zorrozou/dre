package pairfs_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/zorrozou/dre/examples/pairfs"
	d "github.com/zorrozou/dre/pkg/dre"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func fixture(t *testing.T, mode string) d.Request {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write := func(name string, b []byte) string {
		path := filepath.Join(root, name)
		if e := os.WriteFile(path, b, 0400); e != nil {
			t.Fatal(e)
		}
		return path
	}
	left, right := make([]byte, 16), make([]byte, 16)
	for i, b := range [][]byte{left, right} {
		copy(b, []string{"PR-0", "PR-1"}[i])
		binary.LittleEndian.PutUint64(b[4:], 777)
		binary.LittleEndian.PutUint32(b[12:], 35)
	}
	switch mode {
	case "foreign":
		right[4]++
	case "stale":
		right[12]--
	case "wrong-slot":
		right[3] = '0'
	}
	memberA := d.MemberSpec{ID: "first-file", Path: write("a", append(left, []byte("meaningful ")...))}
	memberB := d.MemberSpec{ID: "disk-b", Role: "payload", Path: write("b", append([]byte("guard"), append(right, []byte("bytes")...)...))}
	g := &d.Storage{Target: "first-file", Members: []d.MemberSpec{memberB, memberA}, Views: []d.LayerSpec{{Kind: "slice", ID: "secondary", Inputs: []string{"disk-b"}, Offset: 5, Length: 21}}, Attachments: []d.Binding{{ID: "second", Role: "payload", View: "secondary"}}}
	if mode == "missing" {
		g.Views = nil
		g.Members[0] = d.MemberSpec{ID: "disk-b", Role: "payload", MissingBytes: 21}
		g.Attachments[0].View = "disk-b"
	}
	if mode == "hole" {
		g.Members[0].Gaps = []d.Span{{Offset: 23, Length: 2}}
	}
	q := d.Request{Work: filepath.Join(root, "work"), Output: filepath.Join(root, "out"), Drivers: []string{"pairfs"}, Storage: g, AllowPartial: true}
	for _, dir := range []string{q.Work, q.Output} {
		if e := os.Mkdir(dir, 0700); e != nil {
			t.Fatal(e)
		}
	}
	return q
}
func TestIndependentDevices(t *testing.T) {
	e, err := d.New(pairfs.Driver{})
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"ok", "missing", "stale", "foreign", "wrong-slot", "hole", "no-partial"} {
		t.Run(mode, func(t *testing.T) {
			setup := mode
			if mode == "no-partial" {
				setup = "missing"
			}
			q := fixture(t, setup)
			if mode == "no-partial" {
				q.AllowPartial = false
			}
			p, err := e.Plan(q)
			if err != nil {
				t.Fatal(err)
			}
			origins := 2
			if setup == "missing" {
				origins = 1
			}
			if len(p.View.Parents) != 2 || len(p.Origins) != origins {
				t.Fatal(p.View, p.Origins)
			}
			grant := d.Grant{PlanID: p.ID}
			ctx := context.Background()
			r, err := e.Run(ctx, p, grant)
			if err != nil {
				t.Fatal(err)
			}
			if len(r.Attachments) != 1 || r.Attachments[0].Missing != (setup == "missing") || r.Attachments[0].ID != "second" || r.Attachments[0].Role != "payload" || r.Attachments[0].Size != 21 || len(r.Summary.Gaps) != 0 {
				t.Fatal(r.Attachments, r.Summary)
			}
			expected := map[string][]string{"ok": {"meaningful bytes"}, "hole": {"meaningful ", "by", "s"}, "missing": {"meaningful "}}[mode]
			if len(r.Receipts) != len(expected) || (r.Summary.Status == "completed") != (mode == "ok") {
				t.Fatal(mode, r.Summary, r.Filesystems)
			}
			for i, receipt := range r.Receipts {
				b, err := os.ReadFile(filepath.Join(q.Output, "job-"+p.ID, receipt.File))
				if err != nil || !bytes.Equal(b, []byte(expected[i])) {
					t.Fatal(i, b, err)
				}
			}
			if mode == "ok" {
				ranges := r.Candidates[0].Content
				if len(ranges) != 2 || ranges[1].Physical != 21 || ranges[1].SourceID != "disk-b" || ranges[1].Offset != 11 || r.Candidates[0].File.Key.Generation != "35" {
					t.Fatal(ranges)
				}
			}
			if mode == "hole" && !reflect.DeepEqual(r.Attachments[0].Gaps, []d.Span{{Offset: 18, Length: 2}}) {
				t.Fatal(r.Attachments)
			}
			if mode == "foreign" || mode == "stale" || mode == "wrong-slot" {
				if len(r.Candidates) != 0 || r.Filesystems[0].Status != "unsupported" {
					t.Fatal(r)
				}
			}
			again, err := e.Resume(ctx, p, grant)
			if err != nil || !reflect.DeepEqual(r.Receipts, again.Receipts) || !reflect.DeepEqual(r.Attachments, again.Attachments) {
				t.Fatal("resume", err)
			}
			if setup != "missing" {
				path := q.Storage.Members[0].Path
				if err := os.Rename(path, path+"-moved"); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, make([]byte, 26), 0400); err != nil {
					t.Fatal(err)
				}
				if _, err = e.Resume(ctx, p, grant); !errors.Is(err, d.ErrIdentity) {
					t.Fatal("replacement", err)
				}
			}
		})
	}
}

func TestMemberAuthorization(t *testing.T) {
	e, err := d.New(pairfs.Driver{})
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"id", "role", "duplicate", "shared", "layout", "partition", "unknown", "carve", "builtin", "wrong-view", "range", "single"} {
		q := fixture(t, "ok")
		a := &q.Storage.Attachments[0]
		switch mode {
		case "id":
			a.ID = "data"
		case "role":
			a.Role = "log"
		case "duplicate":
			q.Storage.Attachments = append(q.Storage.Attachments, *a)
		case "shared":
			q.Storage.Views[0].Inputs = []string{"first-file"}
			q.Storage.Members = q.Storage.Members[1:]
		case "layout":
			q.LayoutOnly = true
		case "partition":
			q.Partition = 1
		case "unknown":
			a.View = "absent"
		case "carve":
			q.Drivers = append(q.Drivers, "gzip")
		case "builtin":
			q.Drivers = []string{"ext4"}
		case "wrong-view":
			a.View = q.Storage.Target
		case "single":
			q.Source = q.Storage.Members[1].Path
			q.Storage = nil
		case "range":
			q.Read.Length = 8
		}
		if _, err = e.Plan(q); err == nil {
			t.Fatal(mode)
		}
		for _, dir := range []string{q.Work, q.Output} {
			l, err := os.ReadDir(dir)
			if err != nil || len(l) != 0 {
				t.Fatal(mode, err)
			}
		}
	}
}

func TestLogicalMemberDigest(t *testing.T) {
	engine, err := d.New(pairfs.Driver{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, scenario := range []string{"ordinary", "wrong-source", "wrong-attachment", "wrong-id", "unknown", "duplicate", "repeated", "bad-hex", "absent", "hole", "listing", "limit", "resume"} {
		t.Run(scenario, func(t *testing.T) {
			mode := map[string]string{"absent": "missing", "hole": "hole"}[scenario]
			q := fixture(t, mode)
			dig := func(path string, first int) string {
				b, e := os.ReadFile(path)
				if e != nil {
					t.Fatal(e)
				}
				return fmt.Sprintf("%x", sha256.Sum256(b[first:]))
			}
			source := dig(q.Storage.Members[1].Path, 0)
			side := source
			if mode != "missing" {
				side = dig(q.Storage.Members[0].Path, 5)
			}
			q.MemberSHA256 = []d.MemberDigest{{ID: "second", SHA256: strings.ToUpper(side)}, {ID: "data", SHA256: source}}
			var reject, fail bool
			switch scenario {
			case "wrong-source":
				q.MemberSHA256[1].SHA256 = side
				fail = true
			case "wrong-attachment":
				q.MemberSHA256[0].SHA256 = dig(q.Storage.Members[0].Path, 0)
				fail = true
			case "wrong-id":
				q.MemberSHA256[0].ID = "disk-b"
				reject = true
			case "unknown":
				q.MemberSHA256[0].ID = "secondary"
				reject = true
			case "duplicate":
				q.MemberSHA256[1].ID = "second"
				reject = true
			case "repeated":
				q.MemberSHA256 = append(q.MemberSHA256, q.MemberSHA256[0])
				reject = true
			case "bad-hex":
				q.MemberSHA256[1].SHA256 = "zz" + source[2:]
				reject = true
			case "absent":
				reject = true
			case "hole":
				fail = true
			case "listing", "limit":
				q.MemberSHA256 = q.MemberSHA256[:1]
				q.Output = ""
				q.ListOnly = true
				q.AllowPartial = false
				if scenario == "limit" {
					q.Budget.ReadBytes = 19
				}
			}
			original := append([]d.MemberDigest(nil), q.MemberSHA256...)
			p, e := engine.Plan(q)
			if reject {
				if e == nil {
					t.Fatal("bad plan accepted")
				}
				return
			}
			if e != nil || !reflect.DeepEqual(original, q.MemberSHA256) {
				t.Fatal("input mutated", e)
			}
			if !strings.Contains(p.Algorithm, "+member-sha256/1") {
				t.Fatal(p.Algorithm)
			}
			if !q.ListOnly {
				q.MemberSHA256[0], q.MemberSHA256[1] = q.MemberSHA256[1], q.MemberSHA256[0]
				again, e := engine.Plan(q)
				if e != nil || again.ID != p.ID {
					t.Fatal("unordered", e)
				}
			}
			if !q.ListOnly && p.Request.MemberSHA256[0].ID != "data" {
				t.Fatal("order")
			}
			grant := d.Grant{PlanID: p.ID}
			r, e := engine.Run(ctx, p, grant)
			if fail || scenario == "limit" {
				expect := d.ErrIdentity
				if scenario == "limit" {
					expect = d.ErrBudget
				}
				if !errors.Is(e, expect) || len(r.Receipts) != 0 || len(r.Filesystems) != 0 {
					t.Fatal(r.Summary, e)
				}
				if q.Output != "" {
					items, e := os.ReadDir(q.Output)
					if e != nil || len(items) != 0 {
						t.Fatal(items, e)
					}
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			want := []d.VerifiedMember{{MemberDigest: d.MemberDigest{ID: "data", SHA256: source}, Bytes: 27}, {MemberDigest: d.MemberDigest{ID: "second", SHA256: side}, Bytes: 21}}
			if q.ListOnly {
				want = want[1:]
				if len(r.Receipts) > 0 || r.Attachments[0].MetadataOnly {
					t.Fatal("listing evidence")
				}
			}
			if !reflect.DeepEqual(r.VerifiedMembers, want) {
				t.Fatal(r.VerifiedMembers, want)
			}
			if scenario == "resume" {
				path := q.Storage.Members[0].Path
				st, e := os.Stat(path)
				if e != nil {
					t.Fatal(e)
				}
				b, e := os.ReadFile(path)
				if e != nil {
					t.Fatal(e)
				}
				b[len(b)-1] ^= 1
				if e = os.Chmod(path, 0600); e != nil {
					t.Fatal(e)
				}
				if e = os.WriteFile(path, b, 0600); e != nil {
					t.Fatal(e)
				}
				if e = os.Chmod(path, 0400); e != nil {
					t.Fatal(e)
				}
				if e = os.Chtimes(path, st.ModTime(), st.ModTime()); e != nil {
					t.Fatal(e)
				}
				if _, e = engine.Resume(ctx, p, grant); !errors.Is(e, d.ErrIdentity) {
					t.Fatal(e)
				}
			} else {
				after, e := engine.Resume(ctx, p, grant)
				if e != nil || !reflect.DeepEqual(after.VerifiedMembers, want) {
					t.Fatal(e, after.VerifiedMembers)
				}
			}
		})
	}
}

type watched struct {
	pairfs.Driver
	invoked bool
}

func (w *watched) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	w.invoked = true
	return w.Driver.Probe(ctx, v)
}

func TestDigestBeforeDriver(t *testing.T) {
	driver := &watched{}
	engine, e := d.New(driver)
	if e != nil {
		t.Fatal(e)
	}
	q := fixture(t, "ok")
	q.MemberSHA256 = []d.MemberDigest{{ID: "second", SHA256: strings.Repeat("0", 64)}}
	p, e := engine.Plan(q)
	if e != nil || driver.invoked {
		t.Fatal(e)
	}
	_, e = engine.Run(context.Background(), p, d.Grant{PlanID: p.ID})
	if !errors.Is(e, d.ErrIdentity) || driver.invoked {
		t.Fatal(e, driver.invoked)
	}
}
