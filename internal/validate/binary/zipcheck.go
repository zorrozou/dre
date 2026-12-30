package binary

import (
	"bytes"
	"compress/flate"
	"errors"
	"hash/crc32"
	"io"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate/xlsx"
)

// Local-record decoding and generic archives retain their existing limits.
func (s scope) checkZIP(files []zipFile, limit int64, out *bytes.Buffer) (string, string, error) {
	return s.checkPackage(files, limit, out, nil)
}

// Only a plausible spreadsheet package gets a temporary buffer for
// one bounded part at a time. It shares the existing CRC pass and never
// triggers extra input reads, secondary expansion or file extraction.
func (s scope) checkPackage(files []zipFile, limit int64, out *bytes.Buffer, workbook *xlsx.Probe) (string, string, error) {
	var xmlpart bytes.Buffer
	if limit <= 0 {
		return "", "", c.ErrRange
	}
	const structured = "ZIP directory, local records and lengths agree"
	skipped := ""
	missing := false
	var buf [32 << 10]byte
	for _, z := range files {
		if e := s.ctx.Err(); e != nil {
			return "", "", e
		}
		if z.flags & ^uint16(0x80e) != 0 || z.method != 0 && z.method != 8 {
			skipped = "opaque member or unsupported method, not all member CRCs checked"
			continue
		}
		if z.method == 0 && z.plain != z.packed {
			return "failed", "stored ZIP member has inconsistent lengths", nil
		}
		if z.plain > uint64(limit) {
			skipped = "expanded byte limit, not all member CRCs checked"
			continue
		}
		limit -= int64(z.plain)
		target := out
		observe := workbook.Want(z.local)
		if observe {
			xmlpart.Reset()
			target = &xmlpart
		}
		err := s.zipCRC(z, buf[:], target)
		if err == nil {
			if observe {
				if e := workbook.Observe(s.ctx, z.local, xmlpart.Bytes()); e != nil {
					return "", "", e
				}
			}
			continue
		}
		var bad flate.CorruptInputError
		switch {
		case errors.Is(err, content.ErrGap):
			missing = true
		case errors.Is(err, errZIPMember), errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), errors.As(err, &bad):
			return "failed", "ZIP member CRC32, compressed stream or declared length mismatch", nil
		default:
			return "", "", err
		}
	}
	if missing {
		return "unknown", structured + ", missing payload bytes", nil
	}
	if skipped != "" {
		return "structured", structured + ", " + skipped, nil
	}
	return "passed", structured + ", all member CRC32 and expanded sizes verified, archive metadata not checksummed", nil
}

var errZIPMember = errors.New("inconsistent ZIP member")

func (s scope) zipCRC(z zipFile, buf []byte, out *bytes.Buffer) error {
	if z.packed == 0 {
		if z.method != 0 || z.plain != 0 || z.crc != 0 {
			return errZIPMember
		}
		return nil
	}
	w := c.Span{Offset: s.off + z.data, Length: int64(z.packed)}
	stream, e := content.NewStream(s.ctx, s.v, w)
	if e != nil {
		return e
	}
	var reader io.Reader = stream
	if z.method == 8 {
		dec := flate.NewReader(stream)
		defer dec.Close()
		reader = dec
	}
	var crc uint32
	left := z.plain
	for {
		if e := s.ctx.Err(); e != nil {
			return e
		}
		// Detect an understated length without consuming unlimited output.
		n, e := reader.Read(buf[:min(uint64(len(buf)), left+1)])
		if uint64(n) > left {
			return errZIPMember
		}
		left -= uint64(n)
		if out != nil {
			out.Write(buf[:n])
		}
		crc = crc32.Update(crc, crc32.IEEETable, buf[:n])
		if e == io.EOF {
			break
		}
		if e != nil {
			return e
		}
		if n == 0 {
			return io.ErrNoProgress
		}
	}
	if left != 0 || crc != z.crc || stream.Position() != w.End() {
		return errZIPMember
	}
	return nil
}
