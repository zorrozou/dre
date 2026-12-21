package policy_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/policy"
	"github.com/zorrozou/dre/internal/source"
)

func fixture(t *testing.T) c.Request {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	q := c.Request{Source: filepath.Join(dir, "source"), Work: filepath.Join(dir, "work"), Output: filepath.Join(dir, "out")}
	if err = os.WriteFile(q.Source, []byte("0123456789"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{q.Work, q.Output} {
		if err = os.Mkdir(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	return q
}
func TestCanonicalGrant(t *testing.T) {
	q := fixture(t)
	q.Gaps = []c.Span{{Offset: 6, Length: 1}, {Offset: 2, Length: 2}}
	p, err := policy.Plan(q)
	if err != nil {
		t.Fatal(err)
	}
	slices.Reverse(q.Gaps)
	other, err := policy.Plan(q)
	if err != nil || p.ID != other.ID {
		t.Fatal("non-canonical plan", err)
	}
	g := c.Grant{PlanID: p.ID}
	if err := policy.Validate(p, c.Grant{}); !errors.Is(err, c.ErrGrant) {
		t.Fatal(err)
	}
	if err := policy.Validate(p, g); err != nil {
		t.Fatal(err)
	}
	bad := p
	bad.Request.AllowPartial = true
	if err := policy.Validate(bad, g); err == nil {
		t.Fatal("tampered request")
	}
	bad = p
	bad.View.Read.Length = 2
	if err := policy.Validate(bad, g); err == nil {
		t.Fatal("tampered view")
	}
	q.Gaps[0].Length = 6
	if _, err := policy.Plan(q); err == nil {
		t.Fatal("overlapping gaps")
	}
}
func TestRejectPathAndSwap(t *testing.T) {
	q := fixture(t)
	r := q
	r.Work = r.Output
	if _, e := policy.Plan(r); e == nil {
		t.Fatal("same roots")
	}
	r = q
	r.Directory = "../x"
	if _, e := policy.Plan(r); e == nil {
		t.Fatal("traversal")
	}
	r = q
	r.Output = filepath.Join(filepath.Dir(q.Work), "link")
	if e := os.Symlink(q.Output, r.Output); e == nil {
		if _, e := policy.Plan(r); e == nil {
			t.Fatal("symlink")
		}
	}
	p, e := policy.Plan(q)
	if e != nil {
		t.Fatal(e)
	}
	f, e := source.Open(p.Origin)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	if e = os.Rename(q.Source, q.Source+"-old"); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(q.Source, []byte("9876543210"), 0600); e != nil {
		t.Fatal(e)
	}
	if !errors.Is(f.Check(), c.ErrIdentity) {
		t.Fatal("open handle became stale")
	}
	if e = policy.Validate(p, c.Grant{PlanID: p.ID}); e == nil {
		t.Fatal("source was replaced")
	}
}
