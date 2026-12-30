package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

type capturePieces []content.Piece

func (capturePieces) Descriptor() c.ViewDescriptor { return c.ViewDescriptor{} }
func (p capturePieces) Read(ctx context.Context, _ c.Span, emit func(content.Piece) error) error {
	for _, x := range p {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := emit(x); err != nil {
			return err
		}
	}
	return nil
}

func TestCaptureBytes(t *testing.T) {
	body := []byte("abcdef")
	h := sha256.Sum256(body)
	pin := c.CaptureMatch{Member: "one", Read: c.Span{Offset: 118, Length: 6}, CaptureDigest: c.CaptureDigest{SHA256: hex.EncodeToString(h[:])}}
	piece := func(i int) content.Piece {
		at := int64(118 + i)
		return content.Piece{Extent: c.Extent{Span: c.Span{Offset: at, Length: 3}, SourceID: "one", State: c.Data, Physical: at}, Bytes: body[i : i+3]}
	}
	if e := checkCaptureBytes(t.Context(), capturePieces{piece(0), piece(3)}, pin); e != nil {
		t.Fatal(e)
	}
	for _, edit := range []func(*content.Piece){
		func(p *content.Piece) { p.SourceID = "two" },
		func(p *content.Piece) { p.State = c.Missing; p.Bytes = nil },
		func(p *content.Piece) { p.State = c.Rebuilt },
		func(p *content.Piece) { p.Physical-- },
		func(p *content.Piece) { p.Offset++ },
		func(p *content.Piece) { p.Length++ },
		func(p *content.Piece) { p.Bytes = p.Bytes[:1] },
		func(p *content.Piece) { p.Bytes = []byte("xyz") },
	} {
		parts := capturePieces{piece(0), piece(3)}
		edit(&parts[1])
		if e := checkCaptureBytes(t.Context(), parts, pin); !errors.Is(e, c.ErrIdentity) {
			t.Fatal(e)
		}
	}
	for _, parts := range []capturePieces{nil, {piece(0)}, {piece(3), piece(0)}, {piece(0), piece(3), piece(3)}} {
		if e := checkCaptureBytes(t.Context(), parts, pin); !errors.Is(e, c.ErrIdentity) {
			t.Fatal(e)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if e := checkCaptureBytes(ctx, capturePieces{piece(0), piece(3)}, pin); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
