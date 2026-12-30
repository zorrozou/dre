package dre

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/zorrozou/dre/internal/ledger"
)

// A single catalog can span more source jobs than the in-memory API.
// The standalone ledger here uses only synthetic monotone receipt numbers.
func TestCatalogSourceBoundary(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	var jobs []InventorySource
	for i := 0; i < MaxCatalogJobs; i++ {
		jobs = append(jobs, InventorySource{VersionRef: VersionRef{JobID: fmt.Sprintf("%064x", i), Snapshot: fmt.Sprintf("%064x", i+1)}, Status: "completed",
			Totals: InventoryTotals{Whole: 1, Receipts: 1, Mapped: 1, Bytes: 2, WholeBytes: 2, Unplaced: 1}})
	}
	for _, altered := range []bool{false, true} {
		a, err := ledger.Build(ctx, root, 1<<26, func(s *ledger.Stream) (json.RawMessage, error) {
			for i := range jobs {
				if e := s.Whole(ledger.Key{Size: 2}, ledger.Location{Source: i, Receipt: 0, Flags: ledger.Mapped}); e != nil {
					return nil, e
				}
			}
			if altered {
				jobs[1].Totals.Bytes = 3
				jobs[1].Totals.WholeBytes = 3
				jobs[2].Totals.Bytes = 1
				jobs[2].Totals.WholeBytes = 1
			}
			return json.Marshal(jobs)
		})
		if err != nil {
			t.Fatal(err)
		}
		q := CatalogQuery{ID: a.ID, Check: true}
		b, e := QueryCatalog(ctx, root, q)
		if altered {
			if !errors.Is(e, ErrCorrupt) || !reflect.DeepEqual(b, CatalogPage{}) {
				t.Fatal(e, b)
			}
			continue
		}
		if e != nil || !b.CatalogVerified || b.Contents != 1 || b.Jobs != MaxCatalogJobs || b.ReadBytes != b.Size {
			t.Fatal(e, b)
		}
		for i := 0; i < MaxCatalogJobs; i += 256 {
			c, e := QueryCatalog(ctx, root, CatalogQuery{ID: a.ID, Copies: true, SHA256: strings.Repeat("0", 64), Offset: i, Limit: 256})
			if e != nil || c.CatalogVerified || len(c.Copies) != 256 || c.Rows != MaxCatalogJobs {
				t.Fatal(e, c)
			}
			for j, l := range c.Copies {
				if l.Source != i+j || l.VersionRef != jobs[i+j].VersionRef || l.Grade != "mapped" || l.Receipt != 0 {
					t.Fatal(l)
				}
			}
		}
		c, e := QueryCatalog(ctx, root, CatalogQuery{ID: a.ID, Sources: true, Offset: math.MaxInt})
		if e != nil || len(c.Sources) != 0 || c.Next != 0 || c.Rows != MaxCatalogJobs {
			t.Fatal(c, e)
		}
	}
}

func TestCatalogChecks(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := BuildCatalog(ctx, "", CatalogBuild{}); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e := QueryCatalog(ctx, "", CatalogQuery{}); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	id := strings.Repeat("c", 64)
	for _, q := range []CatalogQuery{
		{}, {ID: id, Sources: true, SHA256: id}, {ID: id, Copies: true}, {ID: id, Summary: true, Offset: 2},
		{ID: id, Summary: true, Check: true}, {ID: id, SHA256: "!"}, {ID: id, Check: true, Limit: 1}, {ID: id, Limit: 257},
	} {
		if _, e := QueryCatalog(t.Context(), "none", q); !errors.Is(e, ErrRange) {
			t.Fatal(q, e)
		}
	}
	for _, q := range []CatalogBuild{{}, {MaxWrite: 10, Jobs: []VersionRef{{JobID: id}, {JobID: id}}}, {MaxWrite: 1, Jobs: make([]VersionRef, MaxCatalogJobs+1)}} {
		if _, e := BuildCatalog(t.Context(), "none", q); !errors.Is(e, ErrRange) {
			t.Fatal(e)
		}
	}
}
