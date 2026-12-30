package graph

import (
	"errors"
	"math"
	"strings"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func captureFixture() c.Request {
	member := func(id string, n int64) c.MemberSpec {
		return c.MemberSpec{ID: id, Path: "image-" + id, Read: c.Span{Offset: 7, Length: n}, Capture: &c.CaptureDigest{Batch: "set.A", Source: "id-" + id, SHA256: strings.Repeat("7c", 32)}}
	}
	return c.Request{VerifyCapture: true, Storage: &c.Storage{Members: []c.MemberSpec{member("a", 17), {ID: "b", MissingBytes: 53}, member("c", 21)}}}
}

func TestCaptureManifest(t *testing.T) {
	q := captureFixture()
	rows, n, err := CaptureManifest(q)
	if err != nil || n != 38 || len(rows) != 2 || rows[0].Member != "a" || rows[1].Member != "c" || rows[1].Source != "id-c" {
		t.Fatal(rows, n, err)
	}
	q.Storage.Members[0].Capture.Source = "changed"
	if rows[0].Source != "id-a" {
		t.Fatal("aliased receipt")
	}
	for _, bad := range []func(*c.Request){
		func(q *c.Request) { q.Storage = nil },
		func(q *c.Request) { q.Storage.Members = nil },
		func(q *c.Request) { q.VerifyCapture = false },
		func(q *c.Request) { q.Storage.Members[0].Capture = nil },
		func(q *c.Request) { q.Storage.Members[0].Read = c.Span{} },
		func(q *c.Request) { q.Storage.Members[0].ID = "d" },
		func(q *c.Request) { q.Storage.Members[1].Capture = q.Storage.Members[0].Capture },
		func(q *c.Request) { q.Storage.Members[1].Path = "unexpected" },
		func(q *c.Request) { q.Storage.Members[1].Read = q.Storage.Members[0].Read },
		func(q *c.Request) { q.Storage.Members[1].MissingBytes = -1 },
		func(q *c.Request) { q.Storage.Members[1].Device = true },
		func(q *c.Request) { q.Storage.Members[0].Capture.Batch = "set.B" },
		func(q *c.Request) { q.Storage.Members[2].Capture.Source = "id-a" },
		func(q *c.Request) { q.Storage.Members[2].Capture.SHA256 = strings.Repeat("1B", 32) },
		func(q *c.Request) { q.Storage.Members[0].Gaps = []c.Span{{Offset: 7, Length: 1}} },
		func(q *c.Request) { q.Gaps = []c.Span{{Length: 1}} },
		func(q *c.Request) { q.Storage.Members = q.Storage.Members[1:2] },
	} {
		q := captureFixture()
		bad(&q)
		if rows, n, e := CaptureManifest(q); e == nil || n != 0 || rows != nil {
			t.Fatal(rows, n, e)
		}
	}
	q = captureFixture()
	q.Budget.ReadBytes = 37
	if _, _, e := CaptureManifest(q); !errors.Is(e, c.ErrBudget) {
		t.Fatal(e)
	}
	q.Budget.ReadBytes = 38
	if _, _, e := CaptureManifest(q); e != nil {
		t.Fatal(e)
	}
	q.Budget.ReadBytes = 0
	q.Storage.Members[0].Read.Length = math.MaxInt64 - 7
	if _, _, e := CaptureManifest(q); !errors.Is(e, c.ErrBudget) {
		t.Fatal(e)
	}
}

func TestCaptureLabels(t *testing.T) {
	q := captureFixture()
	pin := q.Storage.Members[0].Capture
	pin.SHA256 = strings.Repeat("9D", 32)
	m := q.Storage.Members[0]
	if err := prepareCapture(&m); err != nil {
		t.Fatal(err)
	}
	if pin == m.Capture || pin.SHA256 != strings.Repeat("9D", 32) || m.Capture.SHA256 != strings.Repeat("9d", 32) {
		t.Fatal("mutated manifest")
	}
	b := m.Clone()
	b.Capture.Source = "new"
	if m.Capture.Source != pin.Source {
		t.Fatal("mutable selection aliases the plan")
	}
}

func FuzzCaptureManifest(t *testing.F) {
	t.Add("set.A", "copy", strings.Repeat("1a", 32), int64(42), int64(12))
	t.Add("set.B", "id-c", "", int64(-1), int64(0))
	t.Fuzz(func(t *testing.T, batch, source, sum string, off, n int64) {
		q := captureFixture()
		m := &q.Storage.Members[2]
		m.Read = c.Span{Offset: off, Length: n}
		m.Capture = &c.CaptureDigest{Batch: batch, Source: source, SHA256: sum}
		if err := prepareCapture(m); err != nil {
			return
		}
		rows, cost, err := CaptureManifest(q)
		if err != nil {
			if rows != nil || cost != 0 {
				t.Fatal("partly accepted")
			}
			return
		}
		if len(rows) != 2 || rows[1].Batch != rows[0].Batch || rows[1].Source == rows[0].Source || len(rows[1].SHA256) != 64 ||
			!m.Read.Valid() || cost <= 17 || cost-17 != n || rows[1].Read != m.Read {
			t.Fatal("invalid accepted capture")
		}
	})
}
