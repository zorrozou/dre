package engine_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/zorrozou/dre/internal/testkit"
	d "github.com/zorrozou/dre/pkg/dre"
)

func TestDriverPlan(t *testing.T) {
	q := sample(t, testkit.Envelope(4272))
	for _, list := range [][]string{{"unknown"}, {"gzip", "gzip"}, {""}} {
		q.Drivers = list
		if _, e := d.Plan(q); !errors.Is(e, d.ErrGrant) {
			t.Fatal(e)
		}
	}
	q.Drivers = []string{"gzip", "lucene"}
	p, _ := plan(t, q)
	q.Drivers[0] = "bogus"
	if !reflect.DeepEqual(p.Request.Drivers, []string{"lucene", "gzip"}) {
		t.Fatal("caller mutated plan")
	}
	q.Drivers = nil
	def, _ := plan(t, q)
	if def.ID != p.ID {
		t.Fatal("noncanonical drivers")
	}
	q.Drivers = []string{"gzip"}
	p2, _ := plan(t, q)
	if p2.ID == def.ID {
		t.Fatal("scope not bound")
	}
}
func TestMixedBatchAndResume(t *testing.T) {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	z.Name = "../no-use"
	z.Write([]byte("payload"))
	z.Close()
	one := b.Bytes()
	payload := append(bytes.Clone(one), one...)
	payload = append(payload, testkit.Envelope(128)...)
	data := append(make([]byte, (4<<20)-2), payload...)
	for _, which := range []string{"gzip", "lucene", "both"} {
		q := sample(t, data)
		q.Window = 65536
		want := 3
		if which != "both" {
			q.Drivers = []string{which}
			want = 1
			if which == "gzip" {
				want = 2
			}
		}
		p, g := plan(t, q)
		r, e := d.Run(context.Background(), p, g)
		if e != nil || len(r.Receipts) != want || len(r.Candidates) != want || r.Summary.Scanned != int64(len(data)) {
			t.Fatal(e, r.Summary)
		}
		for i, x := range r.Candidates {
			if which != "both" && x.Driver != which {
				t.Fatal(x)
			}
			if x.Driver == "gzip" && !bytes.Equal(read(t, target(p, r.Receipts[i].File)), one) {
				t.Fatal("wrong member")
			}
		}
		after, e := d.Resume(context.Background(), p, g)
		if e != nil || !reflect.DeepEqual(after.Receipts, r.Receipts) {
			t.Fatal(e, after.Summary)
		}
	}
}

func TestCarverRevisions(t *testing.T) {
	q := sample(t, testkit.Envelope(4272))
	base, g := plan(t, q)
	if !reflect.DeepEqual(base.Request.Drivers, []string{"lucene", "gzip"}) {
		t.Fatal(base.Request.Drivers)
	}
	q.Drivers = []string{"iso", "bmp", "wav", "sqlite", "webp"}
	a, _ := plan(t, q)
	if !strings.HasSuffix(a.Algorithm, "+bmp/1+webp/1+wav/1+sqlite/1+iso/1") || a.ID == base.ID {
		t.Fatal(a.Algorithm)
	}
	if _, err := d.Run(t.Context(), a, g); !errors.Is(err, d.ErrGrant) {
		t.Fatal("old approval", err)
	}
	q.Drivers = []string{"webp", "bmp", "iso", "wav", "sqlite"}
	b, _ := plan(t, q)
	if a.ID != b.ID {
		t.Fatal("driver order changed grant")
	}
}
