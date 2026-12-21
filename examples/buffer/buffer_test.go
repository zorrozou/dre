// Package buffer_test reads only committed fields of a partial page.
package buffer_test

import (
	"context"
	"encoding/binary"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	h "github.com/zorrozou/dre/pkg/history"
)

func TestPartialPage(t *testing.T) {
	ctx := context.Background()
	at := h.Stamp{Timeline: "image-2/log/dir-17/page-3", Order: 61}
	b, e := h.NewBuffer(ctx, at, 4096, []h.Patch{
		{At: at, Offset: 4092, Data: []byte{0, 0, 0, 6}},
		{At: at, Offset: 2, Data: []byte("GE")},
		{At: at, Offset: 0, Data: []byte("PA")},
	})
	if e != nil {
		t.Fatal(e)
	}
	id, e := b.Read(ctx, f.Span{Length: 4})
	if e != nil || string(id) != "PAGE" {
		t.Fatal("incomplete header", e)
	}
	n, e := b.Read(ctx, f.Span{Offset: 4092, Length: 4})
	if e != nil || binary.BigEndian.Uint32(n) != 6 {
		t.Fatal("incomplete trailer", e)
	}
	if data, e := b.Read(ctx, f.Span{Offset: 3, Length: 2}); !errors.Is(e, f.ErrGap) || data != nil {
		t.Fatal("used a missing byte")
	}
}
