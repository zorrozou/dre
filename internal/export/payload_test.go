package export

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/job"
)

// Identical logical zeros with different mappings must have distinct cost.
type payloadView struct{ state c.State }

func (payloadView) Descriptor() c.ViewDescriptor { return c.ViewDescriptor{} }
func (v payloadView) Read(_ context.Context, s c.Span, emit func(content.Piece) error) error {
	return emit(content.Piece{Extent: c.Extent{Span: s, State: v.state}, Bytes: make([]byte, s.Length)})
}

func TestStageEnforcesPayload(t *testing.T) {
	root := t.TempDir()
	dir, e := os.OpenRoot(root)
	if e != nil {
		t.Fatal(e)
	}
	defer dir.Close()
	for _, a := range []struct {
		state   c.State
		cap     int64
		started bool
		want    error
	}{
		{c.Data, 3, false, c.ErrIdentity}, {c.Zero, 1, true, c.ErrIdentity},
		{c.Data, -1, false, c.ErrCorrupt}, {c.Zero, 5, false, c.ErrCorrupt},
		{c.Data, 4, true, nil}, {c.Zero, 0, true, nil}} {
		s := c.Span{Length: 4}
		part := Part{ID: "a", Name: "out", Source: s, Logical: s, CheckPayload: true, Payload: a.cap}
		var began bool
		var st job.Stage
		p, err := Stage(t.Context(), dir, payloadView{a.state}, part, func(v job.Stage) error { st = v; return nil }, func() error { began = true; return nil })
		if !errors.Is(err, a.want) || began != a.started || (p != nil) != (a.want == nil) {
			t.Fatal(a, err, began, p)
		}
		if p != nil {
			if err = Verify(t.Context(), dir, p.Temp, p.Receipt); err != nil {
				t.Fatal(err)
			}
			if err = Discard(dir, part, st); err != nil {
				t.Fatal(err)
			}
		}
		if files, err := os.ReadDir(root); err != nil || len(files) != 0 {
			t.Fatal(err, files)
		}
	}
}
