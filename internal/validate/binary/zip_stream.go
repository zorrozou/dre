package binary

import (
	"bytes"
	"compress/flate"
	"errors"
	"hash/crc32"
	"io"
	"math"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

// A sequential writer can put the CRC and both lengths after the data.
// A raw DEFLATE decoder gives us an independent end. Do not search for a
// signature in the payload or take the next local header as that end.
func (s scope) zipStreaming(z zipFile, h []byte, limit int64, out *bytes.Buffer) ([]validate.Match, error) {
	wide := le.Uint32(h[18:]) == math.MaxUint32 || le.Uint32(h[22:]) == math.MaxUint32
	uncertain := func() ([]validate.Match, error) {
		return s.result(30, "unbounded", "ZIP streamed payload, descriptor or verified end unavailable")
	}
	width := 12
	if wide {
		width = 20
	}
	if z.method != 8 || wide && le.Uint16(h[4:]) < 45 || limit <= 0 || s.limit-z.data <= int64(width) || z.plain > uint64(limit) || z.packed > uint64(s.limit-z.data-int64(width)) {
		return uncertain()
	}
	stream, e := content.NewProbingStream(s.ctx, s.v, c.Span{Offset: s.off + z.data, Length: s.limit - z.data})
	if e != nil {
		return nil, e
	}
	start := stream.Position()
	if z.plain != 0 {
		limit = int64(z.plain)
	}
	plain, crc, e := s.measureZIP(stream, uint64(limit), out, z.plain == 0)
	if e != nil {
		var bad flate.CorruptInputError
		if errors.Is(e, content.ErrGap) || errors.Is(e, errZIPMember) || errors.Is(e, io.EOF) || errors.Is(e, io.ErrUnexpectedEOF) || errors.As(e, &bad) {
			return uncertain()
		}
		return nil, e
	}
	packed := uint64(stream.Position() - start)
	if plain == 0 || packed == 0 || z.crc != 0 && z.crc != crc || z.plain != 0 && z.plain != plain || z.packed != 0 && z.packed != packed {
		return uncertain()
	}
	z.crc, z.plain, z.packed = crc, plain, packed
	ok, e := z.streamDescriptor(stream, width)
	if e != nil {
		if errors.Is(e, content.ErrGap) || errors.Is(e, io.EOF) || errors.Is(e, io.ErrUnexpectedEOF) {
			return uncertain()
		}
		return nil, e
	}
	if !ok {
		return uncertain()
	}
	return s.result(stream.Position()-s.off, "passed", "ZIP streamed DEFLATE end, payload CRC32 and descriptor sizes checked. Archive membership and names unverified")
}

func (s scope) measureZIP(stream *content.Stream, limit uint64, out *bytes.Buffer, unknown bool) (uint64, uint32, error) {
	decoder := flate.NewReader(stream)
	defer decoder.Close()
	var buf [32 << 10]byte
	var n uint64
	var crc uint32
	for {
		if err := s.ctx.Err(); err != nil {
			return 0, 0, err
		}
		m, err := decoder.Read(buf[:min(uint64(len(buf)), limit-n+1)])
		n += uint64(m)
		if n > limit {
			if out != nil && unknown {
				return 0, 0, c.ErrBudget
			}
			return 0, 0, errZIPMember
		}
		if out != nil {
			out.Write(buf[:m])
		}
		crc = crc32.Update(crc, crc32.IEEETable, buf[:m])
		if err == io.EOF {
			return n, crc, nil
		}
		if err != nil {
			return 0, 0, err
		}
		if m == 0 {
			return 0, 0, io.ErrNoProgress
		}
	}
}

func (z zipFile) streamDescriptor(stream *content.Stream, width int) (bool, error) {
	var b [24]byte
	if _, err := io.ReadFull(stream, b[:width]); err != nil {
		return false, err
	}
	if z.descriptor(b[:width]) {
		// An unsigned descriptor may itself start with the marker. Refuse a
		// prefix consistent with both layouts. Never read into another record
		// merely to disambiguate such a prefix.
		const marker = 0x08074b50
		word := uint64(marker)
		if width == 20 {
			word |= word << 32
		}
		if z.crc == marker && z.packed == word && z.plain == word {
			return false, nil
		}
		return true, nil
	}
	if string(b[:4]) != "PK\x07\x08" {
		return false, nil
	}
	if _, err := io.ReadFull(stream, b[width:width+4]); err != nil {
		return false, err
	}
	return z.descriptor(b[:width+4]), nil
}
