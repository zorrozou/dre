package lzma

import (
	"context"
	"io"
)

// The first compressed chunk after a dictionary reset supplies its
// own properties. A chunk's range code cannot consume the following header.
type packet struct {
	r    io.ByteReader
	left int
}

func (p *packet) ReadByte() (byte, error) {
	if p.left == 0 {
		return 0, ErrData
	}
	p.left--
	return p.r.ReadByte()
}

func readSize(src io.ByteReader) (int, error) {
	hi, e := src.ReadByte()
	if e != nil {
		return 0, e
	}
	lo, e := src.ReadByte()
	return (int(hi)<<8 | int(lo)) + 1, e
}

// Two decodes one LZMA2 stream through its zero control byte. dictionary
// is the size in bytes, not the filter properties byte.
func Two(ctx context.Context, src io.ByteReader, out io.Writer, dictionary uint32, limit int64) (int64, error) {
	if limit < 0 {
		return 0, ErrLimit
	}
	d := open(ctx, out, dictionary, limit)
	haveDictionary, haveProps, haveState := false, false, false
	for chunks := 0; chunks <= 1<<20; chunks++ {
		if e := ctx.Err(); e != nil {
			return 0, e
		}
		cmd, e := src.ReadByte()
		if e != nil {
			return 0, e
		}
		if cmd == 0 {
			return d.total, d.finish()
		}
		if cmd >= 3 && cmd < 0x80 {
			return 0, ErrData
		}
		if cmd == 1 || cmd >= 0xe0 {
			d.resetDictionary()
			haveDictionary, haveProps, haveState = true, false, false
		}
		if !haveDictionary {
			return 0, ErrData
		}
		want, e := readSize(src)
		if e != nil {
			return 0, e
		}
		if cmd >= 0x80 {
			want += int(cmd&31) << 16
		}
		if int64(want) > limit-d.total {
			return 0, ErrLimit
		}
		if cmd < 3 {
			for j := 0; j < want; j++ {
				v, e := src.ReadByte()
				if e != nil {
					return 0, e
				}
				if e = d.put(v); e != nil {
					return 0, e
				}
			}
			haveState = false
			continue
		}
		encoded, e := readSize(src)
		if e != nil {
			return 0, e
		}
		if encoded < 5 {
			return 0, ErrData
		}
		if cmd >= 0xc0 {
			prop, e := src.ReadByte()
			if e != nil {
				return 0, e
			}
			if e = d.configure(prop); e != nil {
				return 0, ErrData
			}
			haveProps = true
		}
		if !haveProps {
			return 0, ErrData
		}
		if cmd >= 0xa0 {
			d.resetState()
			haveState = true
		}
		if !haveState {
			return 0, ErrData
		}
		p := packet{r: src, left: encoded}
		if e = d.payload(&p, int64(want), true); e != nil {
			return 0, e
		}
		if p.left != 0 {
			return 0, ErrData
		}
	}
	return 0, ErrLimit
}
