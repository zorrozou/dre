// Package tarrecord validates a tar member header and its local extensions.
// It never extracts a pathname or reads a regular file's payload.
package tarrecord

import (
	"archive/tar"
	"bytes"
	"errors"
	"math"
	"strconv"
	"strings"
)

const Block = 512
const MaxMetadata = 1 << 20

var (
	ErrHeader = errors.New("invalid tar metadata")
	ErrType   = errors.New("unsupported tar member")
	ErrLimit  = errors.New("tar metadata limit reached")
)

type Member struct {
	Header *tar.Header
	Data   int64
	// Relative offsets of the headers following local extension records.
	// These belong to this member, not separate archives.
	Headers []int64
}

func Align(n int64) (int64, bool) {
	if n < 0 || n > math.MaxInt64-(Block-1) {
		return 0, false
	}
	return (n + Block - 1) &^ (Block - 1), true
}

func Empty(p []byte) bool {
	for _, b := range p {
		if b != 0 {
			return false
		}
	}
	return true
}

// Read starts at one header. The read function returns exactly n bytes at
// a member-relative offset or an error, which is propagated unchanged.
// A zero header is reported as a nil Header. Each caller must separately
// validate the terminator and its own policy on trailing padding.
func Read(read func(off, n int64) ([]byte, error)) (Member, error) {
	var blob bytes.Buffer
	var m Member
	for {
		at := int64(blob.Len())
		p, e := read(at, Block)
		if e != nil {
			return Member{}, e
		}
		if len(p) != Block {
			return Member{}, ErrHeader
		}
		if Empty(p) {
			if at != 0 {
				return Member{}, ErrHeader
			}
			return Member{}, nil
		}
		if at > MaxMetadata-Block {
			return Member{}, ErrLimit
		}
		if at > 0 {
			m.Headers = append(m.Headers, at)
		}
		blob.Write(p)
		switch p[156] {
		case tar.TypeGNULongName, tar.TypeGNULongLink, tar.TypeXHeader:
			size, err := strconv.ParseInt(strings.Trim(string(p[124:136]), " \x00"), 8, 64)
			if err != nil || size <= 0 {
				return Member{}, ErrHeader
			}
			padded, ok := Align(size)
			if !ok || padded > int64(MaxMetadata-blob.Len()) {
				return Member{}, ErrLimit
			}
			extra, err := read(int64(blob.Len()), padded)
			if err != nil {
				return Member{}, err
			}
			if int64(len(extra)) != padded {
				return Member{}, ErrHeader
			}
			blob.Write(extra)
			continue
		case tar.TypeReg, tar.TypeRegA, tar.TypeDir, tar.TypeSymlink, tar.TypeLink, tar.TypeChar, tar.TypeBlock, tar.TypeFifo:
		default:
			return Member{}, ErrType
		}
		r := bytes.NewReader(blob.Bytes())
		h, err := tar.NewReader(r).Next()
		if err != nil || r.Len() != 0 || h.Size < 0 || h.Typeflag != tar.TypeReg && h.Size != 0 {
			return Member{}, ErrHeader
		}
		for k := range h.PAXRecords {
			if strings.HasPrefix(k, "GNU.sparse.") || k == "SCHILY.realsize" {
				return Member{}, ErrHeader
			}
		}
		m.Header = h
		m.Data = int64(blob.Len())
		return m, nil
	}
}
