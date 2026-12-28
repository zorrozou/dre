package xz

import (
	"bytes"
	"context"
	"crypto/sha256"
	"hash"
	"hash/crc32"
	"hash/crc64"
	"io"
	"math"

	"github.com/zorrozou/dre/internal/lzma"
)

type delta struct {
	out      io.Writer
	history  [256]byte
	pos      byte
	distance byte // zero modulo 256 when distance is 256
}

func (d *delta) Write(p []byte) (int, error) {
	// Filter the buffer privately. The caller may reuse its input.
	var work [4096]byte
	written := 0
	for len(p) > 0 {
		n := min(len(work), len(p))
		for i, v := range p[:n] {
			b := v + d.history[d.pos-d.distance]
			work[i] = b
			d.history[d.pos] = b
			d.pos++
		}
		m, e := d.out.Write(work[:n])
		written += m
		if e != nil {
			return written, e
		}
		if m != n {
			return written, io.ErrShortWrite
		}
		p = p[n:]
	}
	return written, nil
}

var ecma = crc64.MakeTable(crc64.ECMA)

func newCheck(typ byte) (hash.Hash, error) {
	switch typ {
	case 0:
		return nil, nil
	case 1:
		return crc32.NewIEEE(), nil
	case 4:
		return crc64.New(ecma), nil
	case 10:
		return sha256.New(), nil
	default:
		return nil, ErrUnsupported
	}
}
func checkBytes(h hash.Hash) []byte {
	switch v := h.(type) {
	case nil:
		return nil
	case hash.Hash32:
		return le.AppendUint32(nil, v.Sum32())
	case hash.Hash64:
		return le.AppendUint64(nil, v.Sum64())
	default:
		return h.Sum(nil)
	}
}

type bounded struct {
	r    *input
	left int64
}

func (b *bounded) ReadByte() (byte, error) {
	if b.left == 0 {
		return 0, ErrData
	}
	b.left--
	return b.r.ReadByte()
}

type record struct{ unpadded, plain int64 }

func (in *input) readBlock(ctx context.Context, first, typ byte, output io.Writer, remaining int64, window uint32) (record, error) {
	var rec record
	head := (int(first) + 1) * 4
	b, e := in.take(head - 1)
	if e != nil {
		return rec, e
	}
	h, e := properties(append([]byte{first}, b...))
	if e != nil {
		return rec, e
	}
	if window != 0 && h.dict > window {
		return rec, ErrData
	}
	if h.plain > remaining {
		return rec, lzma.ErrLimit
	}
	check, e := newCheck(typ)
	if e != nil {
		return rec, e
	}
	dst := output
	if check != nil {
		if dst == nil {
			dst = check
		} else {
			dst = io.MultiWriter(check, dst)
		}
	}
	if dst != nil {
		for _, distance := range h.delta {
			dst = &delta{out: dst, distance: byte(distance)}
		}
	}
	start := in.consumed
	source := io.ByteReader(in)
	if h.compressed >= 0 {
		source = &bounded{r: in, left: h.compressed}
	}
	available := remaining
	if h.plain >= 0 {
		available = h.plain
	}
	plain, e := lzma.Two(ctx, source, dst, h.dict, available)
	if e != nil {
		if e == lzma.ErrLimit && h.plain >= 0 && h.plain < remaining {
			return rec, ErrData
		}
		return rec, e
	}
	stored := in.consumed - start
	if h.plain >= 0 && plain != h.plain || h.compressed >= 0 && stored != h.compressed {
		return rec, ErrData
	}
	for in.consumed%4 != 0 {
		pad, e := in.ReadByte()
		if e != nil {
			return rec, e
		}
		if pad != 0 {
			return rec, ErrData
		}
	}
	actual := checkBytes(check)
	want, e := in.take(len(actual))
	if e != nil {
		return rec, e
	}
	if !bytes.Equal(actual, want) {
		return rec, ErrCheck
	}
	overhead := int64(head + len(actual))
	if stored > math.MaxInt64-overhead {
		return rec, ErrData
	}
	return record{stored + overhead, plain}, nil
}
