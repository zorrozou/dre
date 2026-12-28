package binary

import (
	"compress/bzip2"
	"compress/flate"
	"compress/zlib"
	"context"
	"errors"
	"io"
	"math/bits"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

// Check the RFC 1950 header and the first DEFLATE block before charging
// a marker. Only the four dictionary-free forms with a 32 KiB window are
// eligible. A stored block must have a matching ones' complement length.
func ZlibHeader(h []byte) bool {
	if len(h) < 7 || h[0] != 0x78 || h[1]&32 != 0 || be.Uint16(h)%31 != 0 {
		return false
	}
	switch (h[2] >> 1) & 3 {
	case 0:
		return le.Uint16(h[3:]) == ^le.Uint16(h[5:])
	case 1:
		return possibleFixed(h[2:min(len(h), 25)])
	case 2:
		return possibleDynamic(h[2:])
	default:
		return false
	}
}

// DEFLATE uses low-bit-first fields, except for the code words. A short
// prefix is inconclusive. Reject only a contradiction in the first block.
func bitField(p []byte, pos, count int) (int, bool) {
	if pos+count > 8*len(p) {
		return 0, false
	}
	var x uint32
	for i := pos / 8; i < (pos+count+7)/8; i++ {
		x |= uint32(p[i]) << (8 * (i - pos/8))
	}
	return int(x>>uint(pos%8)) & ((1 << count) - 1), true
}

func possibleDynamic(p []byte) bool {
	if p[0]>>3 > 29 {
		return false
	}
	n, _ := bitField(p, 13, 4)
	// RFC 1951 code length alphabet. Even the partial Kraft sum
	// cannot exceed one. Be conservative about a single symbol.
	sum := 0
	for i := 0; i < n+4; i++ {
		w, ok := bitField(p, 17+3*i, 3)
		if !ok {
			return true
		}
		if w != 0 {
			sum += 128 >> w
		}
		if sum > 128 {
			return false
		}
	}
	return sum == 128 || sum == 64
}

func possibleFixed(p []byte) bool {
	// Before the first match, the only available history is the literals
	// already encountered. No dictionary is allowed by the zlib probe.
	pos := 3
	for literals := 0; ; literals++ {
		bits9, ok := bitField(p, pos, 9)
		if !ok {
			return true
		}
		code := int(bits.Reverse8(byte(bits9)))
		var length int
		switch {
		case code < 48:
			length = 256 + code/2
			pos += 7
		case code < 192:
			pos += 8
			continue
		case code < 200:
			length = 280 + code - 192
			pos += 8
		default:
			pos += 9
			continue
		}
		if length == 256 {
			return true
		}
		if length > 285 || literals == 0 {
			return false
		}
		if length >= 265 && length < 285 {
			pos += 1 + (length-265)/4
		}
		raw, ok := bitField(p, pos, 5)
		if !ok {
			return true
		}
		d := int(bits.Reverse8(byte(raw)) >> 3)
		if d < 4 {
			return d+1 <= literals
		}
		if d >= 30 {
			return false
		}
		extra := d/2 - 1
		lower := 1 + ((2 + (d & 1)) << extra)
		if lower > literals {
			return false
		}
		tail, ok := bitField(p, pos+5, extra)
		return !ok || lower+tail <= literals
	}
}

func BzipHeader(h []byte) bool {
	if len(h) < 10 || string(h[:3]) != "BZh" || h[3] < '1' || h[3] > '9' {
		return false
	}
	return string(h[4:10]) == "1AY&SY" || string(h[4:10]) == "\x17\x72\x45\x38\x50\x90"
}

var errExpansion = errors.New("expanded byte limit reached")

// Read one extra byte to distinguish exact EOF from expansion overflow.
func consume(ctx context.Context, r io.Reader, left int64) error {
	var buf [32768]byte
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		b := buf[:]
		if left < int64(len(b)) {
			b = b[:left+1]
		}
		n, err := r.Read(b)
		if int64(n) > left {
			return errExpansion
		}
		left -= int64(n)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrNoProgress
		}
	}
}

func Zlib(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	return compressed(ctx, v, off, q, "zlib", 7, ZlibHeader)
}
func Bzip(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	return compressed(ctx, v, off, q, "bzip2", 10, BzipHeader)
}

func compressed(ctx context.Context, v content.View, off int64, q c.Request, codec string, probe int64, accept func([]byte) bool) ([]validate.Match, error) {
	s, e := window(ctx, v, off, q, codec)
	if e != nil {
		return nil, e
	}
	if q.MaxExpanded < 1 {
		return nil, c.ErrRange
	}
	h, ok, e := s.read(0, probe)
	if e != nil || !ok || !accept(h) {
		return nil, e
	}
	in, e := content.NewStream(ctx, v, c.Span{Offset: off, Length: s.limit})
	if e != nil {
		return nil, e
	}
	reason := "single zlib stream with matching Adler-32"
	if codec == "bzip2" {
		reader := &firstBzip{src: in}
		e = consume(ctx, bzip2.NewReader(reader), q.MaxExpanded)
		if reader.err != nil && !errors.Is(reader.err, io.EOF) {
			e = reader.err
		}
		if e == io.EOF && !reader.stopped {
			e = io.ErrUnexpectedEOF
		}
		reason = "one bzip2 stream with matching block and combined CRCs"
	} else {
		var r io.ReadCloser
		r, e = zlib.NewReader(in)
		if e == nil {
			e = consume(ctx, r, q.MaxExpanded)
			if closeErr := r.Close(); e == io.EOF && closeErr != nil {
				e = closeErr
			}
		} else if e == io.EOF {
			e = io.ErrUnexpectedEOF
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	n := max(probe, in.Position()-off)
	var invalid flate.CorruptInputError
	var malformed bzip2.StructuralError
	switch {
	case e == io.EOF:
		return s.result(n, "passed", reason)
	case errors.Is(e, content.ErrGap):
		return s.result(n, "unbounded", "unreadable compressed stream")
	case errors.Is(e, io.ErrUnexpectedEOF):
		return s.result(n, "unbounded", "missing trailer, incomplete stream or compressed byte limit reached")
	case errors.Is(e, errExpansion):
		return s.result(n, "unbounded", errExpansion.Error())
	case errors.Is(e, zlib.ErrChecksum):
		return s.result(n, "failed", "zlib Adler-32 mismatch")
	case errors.As(e, &malformed):
		if malformed == "deprecated randomized files" {
			return s.result(n, "unbounded", "randomized bzip2 blocks unsupported")
		}
		return s.result(n, "failed", "invalid bzip2 structure or checksum")
	case errors.Is(e, zlib.ErrHeader), errors.As(e, &invalid):
		return s.result(n, "failed", "invalid zlib or DEFLATE data")
	default:
		return nil, e
	}
}

// The standard library consumes concatenated bzip2 members. Offer EOF
// immediately after a possible end marker, its CRC and byte alignment.
// Only the decoder can confirm the marker and the checksums. A false
// marker inside damaged data can shorten a probe but cannot authorize it.
type firstBzip struct {
	src       *content.Stream
	bits      uint64
	remaining int
	stopped   bool
	err       error
}

func (r *firstBzip) Read(p []byte) (int, error) {
	for i := range p {
		b, e := r.ReadByte()
		if e != nil {
			return i, e
		}
		p[i] = b
	}
	return len(p), nil
}
func (r *firstBzip) ReadByte() (byte, error) {
	if r.stopped {
		return 0, io.EOF
	}
	b, e := r.src.ReadByte()
	if e != nil {
		r.err = e
		return 0, e
	}
	if r.remaining != 0 {
		r.remaining--
		if r.remaining == 0 {
			r.stopped = true
		}
	} else {
		r.bits = r.bits<<8 | uint64(b)
		const end = 0x177245385090
		for shift := uint(0); shift < 8; shift++ {
			if (r.bits>>shift)&0xffffffffffff == end {
				r.remaining = 4
				break
			}
		}
	}
	return b, nil
}
