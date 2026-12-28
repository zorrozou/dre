package content

import (
	"bytes"
	"compress/flate"
	"compress/zlib"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/xz"
	"github.com/zorrozou/dre/internal/zstd"
)

// Units are small random access objects. Files can consist of many units,
// with independent readable ranges and independent failure boundaries.
const MaxUnit = 1 << 20
const maxUnitProof = 1024

type unitView struct {
	d         c.ViewDescriptor
	stored    View
	codec     string
	alignment int64
	window    int64
	prefix    int64
	minimum   int64
	zeroTail  bool
}

func supported(codec string) bool {
	return codec == "xz" || codec == "zlib" || codec == "deflate" || codec == "lznt1" || codec == "rtime" || codec == "lz4" || codec == "lzjb" || codec == "lzo1x" || codec == "zstd"
}

func leadingFill(codec string) bool {
	return codec == "lz4" || codec == "zstd" || codec == "deflate"
}

// UnitAlignment validates declared placement independently of the bytes.
func UnitAlignment(u c.Unit, n int64) bool {
	if u.MaxWindow != 0 {
		switch u.Codec {
		case "zstd":
			if u.MaxWindow < 1 || u.MaxWindow > zstd.MaxWindow {
				return false
			}
		case "xz":
			if u.MaxWindow < 4096 || u.MaxWindow > MaxUnit {
				return false
			}
		default:
			return false
		}
	}
	if u.Codec == "xz" && (u.Align != 0 || u.PrefixAlign != 0) {
		return false
	}
	a := u.Align
	if u.PrefixAlign != 0 {
		if a != 0 || !leadingFill(u.Codec) {
			return false
		}
		a = u.PrefixAlign
	} else if (u.Codec == "lz4" || u.Codec == "lzo1x") && a != 0 {
		return false
	}
	return a == 0 || a >= 2 && a <= 65536 && a&(a-1) == 0 && n%a == 0
}
func NewUnit(d c.ViewDescriptor, stored View, options c.Unit) (View, error) {
	codec, align, minimum := options.Codec, options.Align, options.MinDecoded
	if d.Read.Length != options.DecodedSize || (options.ZeroTail && minimum == 0) {
		return nil, c.ErrRange
	}
	if stored == nil || !supported(codec) || d.ID == "" || d.Version == "" || !d.Read.Valid() || d.Read.Offset != 0 || d.Read.Length > MaxUnit {
		return nil, c.ErrRange
	}
	in := stored.Descriptor()
	if in.ID == "" || !in.Read.Valid() || in.Read.Offset != 0 || in.Read.Length > MaxUnit {
		return nil, c.ErrRange
	}
	if !UnitAlignment(options, in.Read.Length) {
		return nil, c.ErrRange
	}
	if minimum == 0 {
		minimum = d.Read.Length
	}
	if minimum < 1 || minimum > d.Read.Length {
		return nil, c.ErrRange
	}
	d.Kind = "decode-" + codec
	d.Parents = []string{in.ID}
	return &unitView{d: d, stored: stored, codec: codec, alignment: align, window: options.MaxWindow, prefix: options.PrefixAlign, minimum: minimum, zeroTail: options.ZeroTail}, nil
}
func (u *unitView) Descriptor() c.ViewDescriptor {
	d := u.d
	d.Parents = []string{d.Parents[0]}
	return d
}
func hashBytes(p []byte) string {
	sum := sha256.Sum256(p)
	return hex.EncodeToString(sum[:])
}

type stoppedReader struct {
	ctx context.Context
	r   io.Reader
}

func (r stoppedReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

// bytes.Reader supports ReadByte. Both wrappers leave any following
// bytes in the buffer for the container's independent padding check.
func inflate(ctx context.Context, encoded []byte, size int64, raw bool) ([]byte, int64, error) {
	buf := bytes.NewReader(encoded)
	var r io.ReadCloser
	if raw {
		r = flate.NewReader(buf)
	} else {
		var err error
		r, err = zlib.NewReader(buf)
		if err != nil {
			return nil, 0, c.ErrCorrupt
		}
	}
	out, err := io.ReadAll(io.LimitReader(stoppedReader{ctx, r}, size+1))
	closed := r.Close()
	if e := ctx.Err(); e != nil {
		return nil, 0, e
	}
	if err != nil || closed != nil || int64(len(out)) > size {
		return nil, 0, c.ErrCorrupt
	}
	return out, int64(buf.Len()), nil
}

// Decode only registered algorithms. The input is never passed to an
// external executable. Verify the entire object before emitting any prefix.
func (u *unitView) decode(ctx context.Context, encoded []byte) ([]byte, int64, error) {
	var out []byte
	var pad int64
	var err error
	switch u.codec {
	case "xz":
		src := bytes.NewReader(encoded)
		var sink bytes.Buffer
		stream, e := xz.DecodeWindow(ctx, src, &sink, u.d.Read.Length, uint32(u.window))
		if e != nil || src.Len() != 0 || int64(sink.Len()) != stream.Plain {
			if err := ctx.Err(); err != nil {
				return nil, 0, err
			}
			return nil, 0, c.ErrCorrupt
		}
		out = sink.Bytes()
	case "zstd":
		var used int
		out, used, err = zstd.DecodeWindow(ctx, encoded, int(u.d.Read.Length), int(u.window))
		if err != nil {
			if e := ctx.Err(); e != nil {
				return nil, 0, e
			}
			return nil, 0, c.ErrCorrupt
		}
		pad = int64(len(encoded) - used)
	case "lzo1x":
		out, err = decodeLZO1X(ctx, encoded, u.d.Read.Length)
	case "lzjb":
		out, pad, err = decodeLZJB(ctx, encoded, u.d.Read.Length)
	case "lz4":
		out, err = decodeLZ4(ctx, encoded, u.d.Read.Length)
	case "rtime":
		out, err = decodeRTime(ctx, encoded, u.d.Read.Length)
	case "lznt1":
		out, pad, err = lznt1(ctx, encoded, u.d.Read.Length)
	case "zlib", "deflate":
		out, pad, err = inflate(ctx, encoded, u.d.Read.Length, u.codec == "deflate")
	default:
		return nil, 0, c.ErrCorrupt
	}
	if err != nil {
		return nil, 0, err
	}
	if int64(len(out)) < u.minimum || int64(len(out)) > u.d.Read.Length {
		return nil, 0, c.ErrCorrupt
	}
	if u.zeroTail && int64(len(out)) != u.minimum {
		if int64(len(out)) != u.d.Read.Length {
			return nil, 0, c.ErrCorrupt
		}
		for _, b := range out[u.minimum:] {
			if b != 0 {
				return nil, 0, c.ErrCorrupt
			}
		}
	}
	if pad < 0 || pad >= int64(len(encoded)) || pad != 0 && (u.alignment == 0 || pad >= u.alignment) {
		return nil, 0, c.ErrCorrupt
	}
	for _, b := range encoded[int64(len(encoded))-pad:] {
		if b != 0 {
			return nil, 0, c.ErrCorrupt
		}
	}
	return out, pad, nil
}

func (u *unitView) Read(ctx context.Context, w c.Span, emit func(Piece) error) error {
	return u.read(ctx, w, false, emit)
}
func (u *unitView) read(ctx context.Context, w c.Span, whole bool, emit func(Piece) error) error {
	if !u.d.Read.Contains(w) || emit == nil {
		return c.ErrRange
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	input := u.stored.Descriptor().Read
	if input.Offset != 0 || !input.Valid() || input.Length > MaxUnit {
		return c.ErrCorrupt
	}
	d := &c.Decoding{Codec: u.codec, EncodedSize: input.Length, DecodedSize: u.d.Read.Length, OutputOffset: w.Offset}
	x := c.Extent{Span: w, State: c.Missing, Decoding: d}
	buf := make([]byte, 0, input.Length)
	refs := 0
	err := forward(ctx, u.stored, input, 0, func(p Piece) error {
		if p.Decoding != nil || p.State == c.Decoded {
			return c.ErrCorrupt
		}
		ext, n, e := ownedTrace(p.Extent)
		if e != nil {
			return e
		}
		before := len(d.Inputs)
		d.Inputs = AppendExtent(d.Inputs, ext)
		if before != len(d.Inputs) {
			refs += n + 1
			if refs > maxUnitProof {
				return c.ErrBudget
			}
		}
		if p.State != c.Data && !Reconstructed(p.Extent) {
			if x.Reason == "" {
				x.Reason = "compressed input unavailable"
			}
			if p.Reason == HistoricalGap {
				x.Reason = HistoricalGap
			}
		} else {
			buf = append(buf, p.Bytes...)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if x.Reason != "" {
		if whole {
			return ErrGap
		}
		return emit(Piece{Extent: x})
	}
	if int64(len(buf)) != input.Length {
		return c.ErrCorrupt
	}
	d.InputSHA256 = hashBytes(buf)
	if u.prefix > 0 {
		for d.PrefixPadding < u.prefix && buf[d.PrefixPadding] == 0 {
			d.PrefixPadding++
		}
		if d.PrefixPadding == u.prefix {
			if whole {
				return c.ErrCorrupt
			}
			x.Reason = "no compressed data in first aligned block"
			return emit(Piece{Extent: x})
		}
		buf = buf[d.PrefixPadding:]
	}
	out, pad, e := u.decode(ctx, buf)
	if err = ctx.Err(); err != nil {
		return err
	}
	if e != nil {
		if whole || e != c.ErrCorrupt {
			return e
		}
		x.Reason = fmt.Sprintf("invalid %s stream, output length or padding", u.codec)
		return emit(Piece{Extent: x})
	}
	d.ActualSize = int64(len(out))
	if whole {
		w.Length = d.ActualSize
		x.Span = w
	}
	if w.End() > d.ActualSize {
		x.Reason = "requested bytes exceed actual decoder output"
		return emit(Piece{Extent: x})
	}
	d.Padding = pad
	d.OutputSHA256 = hashBytes(out)
	x.State = c.Decoded
	return emit(Piece{Extent: x, Bytes: out[w.Offset:w.End():w.End()]})
}

func digest(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, b := range []byte(s) {
		if !(b >= '0' && b <= '9' || b >= 'a' && b <= 'f') {
			return false
		}
	}
	return true
}

// Decoded requires a complete one-level input proof. A bare state or digest
// cannot create file bytes. Publication reopens and decodes the same mapping.
func Decoded(e c.Extent) bool {
	d := e.Decoding
	if e.State != c.Decoded || !e.Span.Valid() || e.SourceID != "" || e.Physical != 0 || e.Derivation != nil || d == nil || !supported(d.Codec) {
		return false
	}
	if d.EncodedSize <= 0 || d.EncodedSize > MaxUnit || d.DecodedSize <= 0 || d.DecodedSize > MaxUnit || d.OutputOffset < 0 || d.ActualSize < 1 || d.ActualSize > d.DecodedSize || d.OutputOffset > d.ActualSize-e.Length || d.Padding < 0 || d.Padding >= 65536 || d.Padding >= d.EncodedSize || !digest(d.InputSHA256) || !digest(d.OutputSHA256) {
		return false
	}
	if d.PrefixPadding < 0 || d.PrefixPadding >= d.EncodedSize || d.PrefixPadding >= 65536 || d.PrefixPadding > 0 && (!leadingFill(d.Codec) || d.Padding != 0) || (d.Codec == "lz4" || d.Codec == "lzo1x") && d.Padding != 0 {
		return false
	}
	if len(d.Inputs) == 0 || len(d.Inputs) > maxUnitProof {
		return false
	}
	pos := int64(0)
	for _, p := range d.Inputs {
		if !p.Span.Valid() || p.Offset != pos || p.End() > d.EncodedSize || p.Decoding != nil || !ValidMapping(p.Mapping, p.Length) {
			return false
		}
		if p.State == c.Data {
			if p.SourceID == "" || !(c.Span{Offset: p.Physical, Length: p.Length}).Valid() {
				return false
			}
		} else if !Reconstructed(p) {
			return false
		}
		pos = p.End()
	}
	return pos == d.EncodedSize
}
