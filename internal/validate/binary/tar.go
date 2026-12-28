package binary

import (
	"context"
	"fmt"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/tarrecord"
	"github.com/zorrozou/dre/internal/validate"
)

func PrepareTar(ctx context.Context, v content.View, starts, _ []int64, q c.Request) (validate.Prepared, error) {
	return prepareRecords(ctx, v, starts, q, tarArchive)
}

func Tar(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	return tarArchive(ctx, v, off, q, nil)
}

func tarArchive(ctx context.Context, v content.View, off int64, q c.Request, owned recordSet) ([]validate.Match, error) {
	s, e := window(ctx, v, off, q, "tar")
	if e != nil {
		return nil, e
	}
	s.anchor = 257
	const block = tarrecord.Block
	const seen = 257 + 5
	magic, ok, e := s.read(s.anchor, 5)
	if e != nil || !ok || string(magic) != "ustar" {
		return nil, e
	}
	at := int64(0)
	for count := 0; ; count++ {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		m, err := tarrecord.Read(func(pos, n int64) ([]byte, error) {
			if pos > s.limit-at {
				return nil, errUnavailable
			}
			b, ok, e := s.read(at+pos, n)
			if e != nil {
				return nil, e
			}
			if !ok {
				return nil, errUnavailable
			}
			return b, nil
		})
		switch err {
		case nil:
		case errUnavailable:
			return s.interrupted(at, seen, "unbounded", "tar header or terminator incomplete")
		case tarrecord.ErrType, tarrecord.ErrLimit:
			return s.interrupted(at, seen, "unbounded", err.Error())
		case tarrecord.ErrHeader:
			return s.interrupted(at, seen, "failed", err.Error())
		default:
			return nil, err
		}
		if m.Header == nil {
			if count == 0 {
				return nil, nil
			}
			// A single zero block, or EOF after regular payload, is insufficient.
			tail, ok, e := s.read(at+block, block)
			if e != nil {
				return nil, e
			}
			if !ok || !tarrecord.Empty(tail) {
				return s.interrupted(at, seen, "unbounded", "missing second tar end block")
			}
			return s.result(at+2*block, "structured", fmt.Sprintf("%d tar members with header checksums and two end blocks; payload and first member identity unchecked", count))
		}
		if count >= 100000 {
			return s.interrupted(at, seen, "unbounded", "tar member count limit")
		}
		size, valid := tarrecord.Align(m.Header.Size)
		if !valid || m.Data > s.limit-at || size > s.limit-at-m.Data {
			return s.interrupted(at, seen, "unbounded", "tar member exceeds available record")
		}
		if at != 0 {
			owned.claim(off + at)
		}
		for _, pos := range m.Headers {
			owned.claim(off + at + pos)
		}
		at += m.Data + size
	}
}
