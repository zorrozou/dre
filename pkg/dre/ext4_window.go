package dre

import (
	"crypto/sha256"
	"fmt"
	"math"
)

// MaxExt4RecordWindow bounds the caller-supplied byte slice for a manual
// observation. A window is a contiguous fragment, never an image path.
const MaxExt4RecordWindow = 1 << 20

// Ext4InodeTable describes one alleged group table. FirstBlock refers to
// the start of that group's inode table, not to the start of its group.
type Ext4InodeTable struct {
	Number         uint64 `json:"number"`
	BlockSize      int64  `json:"block_size"`
	InodesPerGroup int64  `json:"inodes_per_group"`
	FirstBlock     int64  `json:"first_block"`
	Group          *int64 `json:"expected_group,omitempty"`
}

// Ext4RecordWindow selects one complete record by exactly one of two
// methods. Start and ByteOffset use bytes relative to the same volume.
type Ext4RecordWindow struct {
	Start      int64
	InodeSize  int64
	ByteOffset *int64
	Table      *Ext4InodeTable
}

type Ext4RecordPosition struct {
	Origin     string          `json:"origin"`
	ByteOffset int64           `json:"byte_offset"`
	InodeSize  int64           `json:"inode_size"`
	Relative   int64           `json:"relative"`
	Table      *Ext4InodeTable `json:"table,omitempty"`
	Group      *int64          `json:"group,omitempty"`
	Index      *int64          `json:"index,omitempty"`
}

type Ext4WindowReport struct {
	Format       string              `json:"format"`
	WindowStart  int64               `json:"window_start"`
	WindowBytes  int                 `json:"window_bytes"`
	WindowSHA256 string              `json:"window_sha256"`
	Geometry     string              `json:"geometry"`
	Position     Ext4RecordPosition  `json:"position"`
	Record       RawExt4RecordReport `json:"record"`
}

// Position checks the proposed geometry without reading any sample. A
// successful calculation cannot establish that this group belongs here.
func (w Ext4RecordWindow) Position() (Ext4RecordPosition, error) {
	var zero Ext4RecordPosition
	size := w.InodeSize
	if w.Start < 0 || size < 128 || size > 65536 || size&(size-1) != 0 || (w.ByteOffset == nil) == (w.Table == nil) {
		return zero, ErrRange
	}
	pos := Ext4RecordPosition{InodeSize: size}
	if w.Table == nil {
		pos.ByteOffset = *w.ByteOffset
		pos.Origin = "manual_byte_offset"
	} else {
		table := *w.Table
		block, per := table.BlockSize, table.InodesPerGroup
		if table.Number < 1 || table.Number > math.MaxUint32 || block < 1024 || block > 65536 || block&(block-1) != 0 ||
			block < size || per < 8 || per > 8*block || per%8 != 0 || table.FirstBlock <= 0 {
			return zero, ErrRange
		}
		ordinal := int64(table.Number) - 1
		group, index := ordinal/per, ordinal%per
		if table.Group != nil {
			if *table.Group != group {
				return zero, ErrRange
			}
			expected := group
			table.Group = &expected
		}
		// Both factors are bounded above. Check the full claimed table and
		// its base before multiplying an arbitrary caller-supplied block.
		if table.FirstBlock > (math.MaxInt64-per*size)/block {
			return zero, ErrRange
		}
		pos.ByteOffset = table.FirstBlock*block + index*size
		pos.Origin = "manual_inode_table"
		pos.Table = &table
		pos.Group = &group
		pos.Index = &index
	}
	if pos.ByteOffset < w.Start || pos.ByteOffset > math.MaxInt64-size {
		return zero, ErrRange
	}
	pos.Relative = pos.ByteOffset - w.Start
	if pos.Relative > MaxExt4RecordWindow-size {
		return zero, ErrRange
	}
	return pos, nil
}

// DecodeExt4Window decodes only a complete caller-selected inode. There
// is no probing, rounding, zero filling, fallback or external access.
func DecodeExt4Window(data []byte, w Ext4RecordWindow, opts RawExt4RecordOptions) (Ext4WindowReport, error) {
	var zero Ext4WindowReport
	if !opts.IncludeLive {
		return zero, ErrGrant
	}
	pos, e := w.Position()
	if e != nil {
		return zero, e
	}
	n := int64(len(data))
	if n > MaxExt4RecordWindow || n > math.MaxInt64-w.Start || n < pos.Relative+pos.InodeSize {
		return zero, ErrRange
	}
	record, e := DecodeRawExt4Record(data[pos.Relative:pos.Relative+pos.InodeSize], opts)
	if e != nil {
		return zero, e
	}
	return Ext4WindowReport{
		Format: "ext4-record-window/1", WindowStart: w.Start, WindowBytes: len(data), WindowSHA256: fmt.Sprintf("%x", sha256.Sum256(data)),
		Geometry: "unverified", Position: pos, Record: record,
	}, nil
}
