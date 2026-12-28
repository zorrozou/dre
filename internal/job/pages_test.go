package job

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/source"
)

func testCatalog(t *testing.T) (*Store, *State, string) {
	t.Helper()
	path, object, e := source.Directory(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	id := checksum([]byte("synthetic task"))
	store, e := Open(path, object, id, true, true)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(store.Close)
	st := &State{Phase: "export"}
	st.Plan.ID = id
	st.Plan.Request.Budget.Candidates = minPublication + 1
	for i := 0; i < minPublication; i++ {
		st.Report.Candidates = append(st.Report.Candidates, c.Candidate{ID: fmt.Sprintf("file-%d", i)})
	}
	st.Report.Summary.Candidates = minPublication
	return store, st, filepath.Join(path, Folder(id))
}
func TestPublicationInterleaved(t *testing.T) {
	store, st, dir := testCatalog(t)
	p := store.BeginPublication(st)
	if e := p.Save(st); e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 24 {
				b, e := os.ReadFile(filepath.Join(dir, stateName))
				var d document
				if e != nil || json.Unmarshal(b, &d) != nil || checksum(d.Publication) != d.Digest || d.Body != nil {
					t.Error("incomplete header", e)
					return
				}
				a, e := store.restorePublication(st.Plan.ID, d.Publication, MaxState-len(b))
				if e != nil || !reflect.DeepEqual(a.Report.Candidates, st.Report.Candidates) || len(a.Report.Receipts) != a.Report.Summary.Delivered {
					t.Error("broken snapshot", e)
					return
				}
				for i, r := range a.Report.Receipts {
					if r.CandidateID != a.Report.Candidates[i].ID {
						t.Error("wrong candidate")
						return
					}
				}
			}
		})
	}
	defer wg.Wait()
	for i := range st.Report.Candidates {
		st.Report.Receipts = append(st.Report.Receipts, c.Receipt{CandidateID: st.Report.Candidates[i].ID, Verified: true})
		st.Report.Summary.Delivered++
		if e := p.Save(st); e != nil {
			t.Fatal(e)
		}
	}
	if len(p.pages) != minPublication/perPage {
		t.Fatal(len(p.pages))
	}
	st.Report.Receipts = st.Report.Receipts[:10]
	st.Report.Summary.Delivered = 10
	if e := p.Save(st); !errors.Is(e, c.ErrCorrupt) {
		t.Fatal(e)
	}
	st.Phase = "done"
	if q := store.BeginPublication(st); q != nil {
		t.Fatal("expected inline completion")
	}
}
func TestPublicationPageGuards(t *testing.T) {
	store, st, dir := testCatalog(t)
	p := store.BeginPublication(st)
	row := frozen{st.Plan.ID, st.Markers, st.Report.Candidates}
	a, e := store.page(row, MaxState)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = store.page(row, a.Size-1); !errors.Is(e, errInline) {
		t.Fatal(e)
	}
	if _, e = a.read(store.root, a.Size-1); !errors.Is(e, c.ErrCorrupt) {
		t.Fatal(e)
	}
	other := *store
	other.lock = nil
	if _, e = other.page(row, MaxState); !errors.Is(e, c.ErrGrant) {
		t.Fatal(e)
	}
	if e = other.BeginPublication(st).Save(st); !errors.Is(e, c.ErrGrant) {
		t.Fatal(e)
	}
	leaf := filepath.Join(dir, a.name())
	before, e := os.Stat(leaf)
	if e != nil {
		t.Fatal(e)
	}
	if e = p.Save(st); e != nil {
		t.Fatal(e)
	}
	after, e := os.Stat(leaf)
	if e != nil || !os.SameFile(before, after) {
		t.Fatal("replaced immutable page", e)
	}
	if e = os.WriteFile(leaf, []byte("unknown"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = store.page(row, MaxState); !errors.Is(e, c.ErrCorrupt) {
		t.Fatal(e)
	}
	if got, e := os.ReadFile(leaf); e != nil || string(got) != "unknown" {
		t.Fatal(e)
	}
}
func FuzzPageLimit(f *testing.F) {
	valid := checksum([]byte("digest"))
	f.Add(valid, 4, 3)
	f.Add(valid, 7, 7)
	f.Add("no", 0, -1)
	f.Fuzz(func(t *testing.T, id string, n, budget int) {
		p := pageRef{Digest: id, Size: n}
		if p.valid(budget) {
			if n < 1 || budget < n || len(id) != 64 || filepath.Base(p.name()) != p.name() || !filepath.IsLocal(p.name()) {
				t.Fatal("bad reference")
			}
			for _, c := range id {
				if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
					t.Fatal(c)
				}
			}
		}
	})
}
