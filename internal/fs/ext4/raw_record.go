package ext4

import (
	"crypto/sha256"
	"fmt"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// RawOptions is intentionally separate from options for a checked volume.
// The caller is supplying an assumed Linux layout and an exact byte slice.
type RawOptions struct {
	IncludeLive   bool
	Details       bool
	Map           bool
	AssumeClassic bool
}

type RawRecord struct {
	Format       string         `json:"format"`
	Driver       f.Spec         `json:"driver"`
	Layout       string         `json:"layout"`
	RecordSHA256 string         `json:"record_sha256"`
	Length       int            `json:"record_bytes"`
	RecordCheck  string         `json:"record_check"`
	Location     string         `json:"location"`
	Allocation   string         `json:"allocation"`
	Fields       *f.InodeFields `json:"fields"`
	Details      *RawDetails    `json:"details,omitempty"`
	Mapping      *RawMapping    `json:"mapping,omitempty"`
}

// RawDetails does not join feature-dependent block, ACL, or checksum
// words. Neither block units nor the presence of those features is known.
type RawDetails struct {
	Extra         uint16       `json:"extra_size"`
	UID           uint32       `json:"uid"`
	GID           uint32       `json:"gid"`
	BlocksHigh    uint16       `json:"blocks_hi_word"`
	VersionLow    uint32       `json:"version_low"`
	VersionHigh   *uint32      `json:"version_high,omitempty"`
	Project       *uint32      `json:"project_raw,omitempty"`
	AttributeLow  uint32       `json:"attribute_lo_word"`
	AttributeHigh uint16       `json:"attribute_hi_word"`
	ChecksumLow   uint16       `json:"checksum_lo_word"`
	ChecksumHigh  *uint16      `json:"checksum_hi_word,omitempty"`
	ATime         f.InodeTime  `json:"atime"`
	CTime         f.InodeTime  `json:"ctime"`
	MTime         f.InodeTime  `json:"mtime"`
	Created       *f.InodeTime `json:"created,omitempty"`
}

// RawMapping is a report about words in a record. It has no physical
// source and cannot be used by a content reader.
type RawMapping struct {
	State        string            `json:"state"`
	Header       *f.InodeMapHeader `json:"header,omitempty"`
	Slots        []f.InodeSlot     `json:"slots,omitempty"`
	ClassicWords []uint32          `json:"classic_words,omitempty"`
}

func rawDetails(b []byte) *RawDetails {
	end := 128
	if len(b) > 128 {
		end += int(u16(b, 128))
	}
	b = b[:end]
	out := &RawDetails{
		Extra: uint16(end - 128), UID: uint32(u16(b, 2)) | uint32(u16(b, 120))<<16, GID: uint32(u16(b, 24)) | uint32(u16(b, 122))<<16,
		BlocksHigh: u16(b, 116), VersionLow: u32(b, 36), VersionHigh: inodeExtraWord(b, 152), Project: inodeExtraWord(b, 156),
		AttributeLow: u32(b, 104), AttributeHigh: u16(b, 118), ChecksumLow: u16(b, 124),
		ATime: inodeTime(b, 8, 140), CTime: inodeTime(b, 12, 132), MTime: inodeTime(b, 16, 136),
	}
	if end >= 132 {
		hi := u16(b, 130)
		out.ChecksumHigh = &hi
	}
	if end >= 148 {
		birth := inodeTime(b, 144, 148)
		out.Created = &birth
	}
	return out
}

func rawMap(b []byte, in inode, classic bool) (*RawMapping, error) {
	if classic {
		if in.flags != 0 && !(in.kind == modeDir && in.flags == 0x1000) {
			return nil, f.ErrCorrupt
		}
		out := &RawMapping{State: "assumed_classic", ClassicWords: make([]uint32, 15)}
		for i := range out.ClassicWords {
			out.ClassicWords[i] = u32(b, 40+i*4)
		}
		return out, nil
	}
	switch {
	case in.flags&inlineFlag != 0 && in.flags&extentFlag != 0:
		return &RawMapping{State: "conflicting_flags"}, nil
	case in.flags&inlineFlag != 0:
		return &RawMapping{State: "inline_flag"}, nil
	case in.flags&extentFlag == 0:
		return &RawMapping{State: "unknown_layout"}, nil
	}
	m := rootWords(b)
	if m.Header == nil {
		return &RawMapping{State: "invalid_header"}, nil
	}
	for i := range m.Slots {
		m.Slots[i].State = "outside_count"
		if i < int(m.Header.Entries) {
			m.Slots[i].State = "in_count"
		}
	}
	return &RawMapping{State: "unverified_root", Header: m.Header, Slots: m.Slots}, nil
}

func DecodeRawLinuxRecord(b []byte, opts RawOptions) (RawRecord, error) {
	var zero RawRecord
	if !opts.IncludeLive {
		return zero, c.ErrGrant
	}
	if opts.AssumeClassic && !opts.Map {
		return zero, f.ErrRange
	}
	if len(b) < 128 || len(b) > 65536 || len(b)&(len(b)-1) != 0 {
		return zero, f.ErrRange
	}
	if emptyInode(b) || !validInodeExtra(b) {
		return zero, f.ErrCorrupt
	}
	in := inodeHeader(0, 0, b)
	size := int64(u32(b, 4)) | int64(u32(b, 108))<<32
	if size < 0 || in.flags&(encryptedFlag|eaInodeFlag) != 0 || in.kind != modeFile && in.kind != modeDir {
		return zero, f.ErrCorrupt
	}
	report := RawRecord{Format: "ext4-raw-record/1", Driver: Driver{}.Spec(), Layout: "assumed_linux",
		RecordSHA256: fmt.Sprintf("%x", sha256.Sum256(b)), Length: len(b), RecordCheck: "unverified", Location: "unverified",
		Allocation: "unknown", Fields: observedFields(in, size)}
	if opts.Details {
		report.Details = rawDetails(b)
	}
	if opts.Map {
		m, e := rawMap(b, in, opts.AssumeClassic)
		if e != nil {
			return zero, e
		}
		report.Mapping = m
	}
	return report, nil
}
