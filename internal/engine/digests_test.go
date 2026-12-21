package engine_test

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/engine"
	"github.com/zorrozou/dre/internal/export"
	"github.com/zorrozou/dre/internal/job"
	"github.com/zorrozou/dre/internal/policy"
	d "github.com/zorrozou/dre/pkg/dre"
)

func hashOf(v string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(v))) }
func TestOriginalSelection(t *testing.T) {
	reg, e := driver.New(inventoryDriver{})
	if e != nil {
		t.Fatal(e)
	}
	ctx := t.Context()
	q := sample(t, []byte("A11112222"))
	q.Drivers = []string{"item"}
	first, second := hashOf("1111"), hashOf("2222")
	q.MatchSHA256 = []string{strings.ToUpper(second), second}
	p, e := policy.PlanWith(reg, q)
	if e != nil || len(p.Request.MatchSHA256) != 1 || p.Request.MatchSHA256[0] != second {
		t.Fatal(p, e)
	}
	grant := d.Grant{PlanID: p.ID}
	q.MatchSHA256[0] = first
	if p.Request.MatchSHA256[0] != second {
		t.Fatal("plan aliases request")
	}
	q.MatchSHA256 = []string{first}
	other, e := policy.PlanWith(reg, q)
	if e != nil || other.ID == p.ID {
		t.Fatal(other, e)
	}
	if _, e = engine.RunWith(reg, ctx, other, grant, false, nil); !errors.Is(e, d.ErrGrant) {
		t.Fatal(e)
	}
	stop := errors.New("pause")
	_, e = engine.RunWith(reg, ctx, p, grant, false, func(event string) error {
		if event == "intent" {
			return stop
		}
		return nil
	})
	if !errors.Is(e, stop) {
		t.Fatal(e)
	}
	for range 2 {
		r, e := engine.RunWith(reg, ctx, p, grant, true, nil)
		if e != nil || r.Summary.DigestChecks != 2 || r.Summary.DigestMatches != 1 || r.Summary.Withheld != 1 || len(r.Receipts) != 1 || r.Receipts[0].SHA256 != second || string(read(t, target(p, r.Receipts[0].File))) != "2222" {
			t.Fatal(r, e)
		}
		invalid := r.Candidates[0]
		invalid.Disposition = "mapped"
		if _, e := export.Parts(p, invalid, nil); !errors.Is(e, d.ErrGrant) {
			t.Fatal("wrong original", e)
		}
	}
	q.ObjectIDs = []string{"3"}
	amb, e := policy.PlanWith(reg, q)
	if e != nil {
		t.Fatal(e)
	}
	r, e := engine.RunWith(reg, ctx, amb, d.Grant{PlanID: amb.ID}, false, nil)
	if e != nil || len(r.Summary.AmbiguousObjects) != 1 || len(r.Receipts) != 0 || r.Summary.DigestChecks != 0 || len(r.Summary.UnmatchedSHA256) != 1 {
		t.Fatal(r, e)
	}
	q.Directory = "a"
	scoped, e := policy.PlanWith(reg, q)
	if e != nil {
		t.Fatal(e)
	}
	r, e = engine.RunWith(reg, ctx, scoped, d.Grant{PlanID: scoped.ID}, false, nil)
	if e != nil || len(r.Receipts) != 1 || r.Receipts[0].SHA256 != first || r.Summary.DigestChecks != 1 || r.Candidates[1].CheckedSHA256 != "" {
		t.Fatal(r, e)
	}
	q.MatchSHA256 = make([]string, 4097)
	if _, e := policy.PlanWith(reg, q); !errors.Is(e, d.ErrBudget) {
		t.Fatal(e)
	}
}
func TestOriginalReplayRejectsSwappedContent(t *testing.T) {
	reg, e := driver.New(inventoryDriver{})
	if e != nil {
		t.Fatal(e)
	}
	for _, event := range []string{"validated", "intent", "receipt"} {
		t.Run(event, func(t *testing.T) {
			q := sample(t, []byte("A11112222"))
			q.Drivers = []string{"item"}
			q.MatchSHA256 = []string{hashOf("1111")}
			p, e := policy.PlanWith(reg, q)
			if e != nil {
				t.Fatal(e)
			}
			grant := d.Grant{PlanID: p.ID}
			halt := errors.New("interruption")
			_, e = engine.RunWith(reg, t.Context(), p, grant, false, func(at string) error {
				if at == event {
					return halt
				}
				return nil
			})
			if !errors.Is(e, halt) {
				t.Fatal(e)
			}
			store, e := job.Open(q.Work, p.WorkObject, p.ID, true, false)
			if e != nil {
				t.Fatal(e)
			}
			st, e := store.Load(p.ID)
			if e != nil {
				t.Fatal(e)
			}
			name := st.Report.Candidates[0].ID + ".bin"
			switch event {
			case "validated":
				st.Report.Candidates[0].File.Runs[0].Physical = 5
			case "intent":
				st.Pending.Receipt.SHA256 = hashOf("2222")
			case "receipt":
				st.Report.Receipts[0].SHA256 = hashOf("2222")
			}
			e = store.Save(st)
			store.Close()
			if e != nil {
				t.Fatal(e)
			}
			_, e = engine.RunWith(reg, t.Context(), p, grant, true, nil)
			if e == nil {
				t.Fatal("accepted swapped content")
			}
			if event == "receipt" {
				if string(read(t, target(p, name))) != "1111" {
					t.Fatal("changed prior delivery")
				}
			} else if _, e = os.Stat(target(p, name)); !os.IsNotExist(e) {
				t.Fatal("published", e)
			}
		})
	}
}
