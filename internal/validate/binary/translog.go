package binary

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"hash/crc32"
	"io"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

const TranslogMagic = "\x3f\xd7\x6c\x17\x08translog"
const translogLimit = 1 << 18

var errLogField = errors.New("invalid translog field")

// bound applies to one checksummed body, excluding the length and checksum.
// The stream and hash buffers are reused across operations. No document,
// routing value, reason, identifier or source length controls an allocation.
type logFields struct {
	r    *bufio.Reader
	left int64
	err  error
}

func (b *logFields) invalid() {
	if b.err == nil {
		b.err = errLogField
	}
}

func (b *logFields) octet() byte {
	if b.err != nil {
		return 0
	}
	if b.left == 0 {
		b.invalid()
		return 0
	}
	x, err := b.r.ReadByte()
	b.err = err
	b.left--
	return x
}

func (b *logFields) skip(n int64) {
	if b.err != nil {
		return
	}
	if n < 0 || n > b.left {
		b.invalid()
		return
	}
	_, b.err = b.r.Discard(int(n))
	b.left -= n
}

func (b *logFields) number() uint64 {
	var v uint64
	for range 8 {
		v = v<<8 | uint64(b.octet())
	}
	return v
}

func (b *logFields) size() int64 {
	var n int64
	for i := 0; i < 5; i++ {
		v := b.octet()
		if i == 4 && v > 7 || i > 0 && v == 0 {
			b.invalid()
			return 0
		}
		n |= int64(v&127) << (7 * i)
		if v < 128 {
			return n
		}
	}
	b.invalid()
	return 0
}

// StreamOutput writes the number of UTF-16 units. Each unit occupies
// one to three bytes; a surrogate pair occupies two units, not one rune.
// No strings are materialized. Limit the work spent on a single field.
func (b *logFields) text(required bool) {
	n := b.size()
	if n > b.left || n > 1<<20 || required && n == 0 {
		b.invalid()
		return
	}
	for ; n > 0 && b.err == nil; n-- {
		first := b.octet()
		switch {
		case first < 128:
		case first >= 0xc2 && first <= 0xdf:
			if b.octet()&0xc0 != 0x80 {
				b.invalid()
			}
		case first >= 0xe0 && first <= 0xef:
			second := b.octet()
			if second&0xc0 != 0x80 || first == 0xe0 && second < 0xa0 || b.octet()&0xc0 != 0x80 {
				b.invalid()
			}
		default:
			b.invalid()
		}
	}
}

// Version-specific field order per Elasticsearch 8.17 Translog.Operation.
// Only check the envelope: skip document contents without interpreting them.
func (b *logFields) operation(term uint64) error {
	kind := b.octet()
	switch kind {
	case 1, 2: // create / index
		f := b.size()
		if f < 9 || f > 11 {
			b.invalid()
			break
		}
		b.text(true)
		if f < 11 {
			b.text(true)
		}
		b.skip(b.size())
		switch b.octet() {
		case 0:
		case 1:
			b.text(false)
		default:
			b.invalid()
		}
		b.skip(8)
		if f == 9 {
			b.skip(1)
		}
		b.skip(8)
	case 3: // delete
		f := b.size()
		if f < 5 || f > 7 {
			b.invalid()
			break
		}
		if f < 7 {
			b.text(true)
		}
		b.text(true)
		if f < 7 {
			b.text(true)
			b.skip(b.size())
		}
		b.skip(8)
		if f == 5 {
			b.skip(1)
		}
	case 4: // no-op has its reason after sequence number and term
	default:
		b.invalid()
	}
	if int64(b.number()) < 0 || b.number() > term {
		b.invalid()
	}
	if kind == 4 {
		b.text(false)
	}
	if b.left != 0 {
		b.invalid()
	}
	return b.err
}

func logTruncated(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, content.ErrGap)
}

// Translog accepts the v3 checksummed header and consecutive whole operations.
// Without a matching shard checkpoint even the end of an authorized view is
// not evidence of the durable offset. Never convert this into a complete file.
func Translog(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	s, err := window(ctx, v, off, q, "es-translog-v3")
	if err != nil {
		return nil, err
	}
	h, ok, err := s.read(0, 21)
	if err != nil || !ok || string(h[:13]) != TranslogMagic {
		return nil, err
	}
	if be.Uint32(h[13:]) != 3 {
		return nil, nil
	}
	size := int64(be.Uint32(h[17:]))
	if size == 0 || size > 1024 {
		return s.result(21, "failed", "invalid or unsupported translog identifier length")
	}
	first := 33 + size
	h, ok, err = s.read(0, first)
	if err != nil {
		return nil, err
	}
	if !ok {
		return s.short(21)
	}
	for _, v := range h[21 : 21+size] {
		if v < 0x21 || v > 0x7e {
			return s.result(21, "failed", "unsupported translog identifier")
		}
	}
	term := be.Uint64(h[first-12:])
	if int64(term) < 0 || crc32.ChecksumIEEE(h[:first-4]) != be.Uint32(h[first-4:]) {
		return s.result(21, "failed", "invalid translog primary term or header CRC32")
	}
	if first == s.limit {
		return s.result(first, "unbounded", "valid translog header without operations")
	}
	stream, err := content.NewStream(ctx, v, c.Span{Offset: off + first, Length: s.limit - first})
	if err != nil {
		return nil, err
	}
	var word [4]byte
	var body io.LimitedReader
	checksum := crc32.NewIEEE()
	hashed := io.TeeReader(&body, checksum)
	reader := bufio.NewReaderSize(hashed, 4096)
	good, pos := 0, first
	stop := func(status, reason string) ([]validate.Match, error) {
		if good == 0 {
			return s.result(first, status, reason)
		}
		return s.result(pos, "prefix", fmt.Sprintf("translog operations with checked CRC32: %d, %s, durable offset and commit state unknown", good, reason))
	}
	for good < translogLimit {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		if _, err = io.ReadFull(stream, word[:]); err != nil {
			if logTruncated(err) {
				return stop("unbounded", "no subsequent record length available")
			}
			return nil, err
		}
		n := int64(be.Uint32(word[:]))
		if n < 22 || n > 0x7fffffff {
			return stop("failed", "invalid next operation length")
		}
		if n > s.limit-pos-4 {
			return stop("unbounded", "operation exceeds available input")
		}
		body = io.LimitedReader{R: stream, N: n - 4}
		checksum.Reset()
		reader.Reset(hashed)
		fields := logFields{r: reader, left: body.N}
		if err = fields.operation(term); err != nil {
			if logTruncated(err) {
				return stop("unbounded", "missing bytes within an operation")
			}
			if errors.Is(err, errLogField) {
				return stop("failed", "unsupported or malformed operation")
			}
			return nil, err
		}
		if body.N != 0 || reader.Buffered() != 0 {
			return nil, c.ErrCorrupt
		}
		if _, err = io.ReadFull(stream, word[:]); err != nil {
			if logTruncated(err) {
				return stop("unbounded", "operation checksum unavailable")
			}
			return nil, err
		}
		if checksum.Sum32() != be.Uint32(word[:]) {
			return stop("failed", "next operation failed CRC32")
		}
		pos += 4 + n
		good++
	}
	return stop("unbounded", "operation count limit")
}
