package ext4

import (
	"crypto/sha256"
	"fmt"
	"math"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// RecordOptions describes an already acquired inode sample. Without the
// inode bitmap even a record that looks deleted can be an allocated object.
type RecordOptions struct {
	Number         uint64
	IncludeLive    bool
	AllowUnchecked bool
	Details        bool
	Map            bool
}

// DetachedRecord is metadata only. Never accept it where a scanned object,
// a table address or an allocation observation is required.
type DetachedRecord struct {
	Format       string         `json:"format"`
	Driver       f.Spec         `json:"driver"`
	Volume       string         `json:"volume"`
	Number       uint64         `json:"number"`
	BlockSize    int64          `json:"block_size"`
	InodeSize    int64          `json:"inode_size"`
	SuperSHA256  string         `json:"superblock_sha256"`
	RecordSHA256 string         `json:"record_sha256"`
	SuperCheck   string         `json:"superblock_check"`
	RecordCheck  string         `json:"record_check"`
	CheckBits    int            `json:"record_check_bits"`
	Location     string         `json:"location"`
	Allocation   string         `json:"allocation"`
	Fields       *f.InodeFields `json:"fields"`
}

// DecodeRecord never opens a source. Only the supplied header and record
// bytes are examined. In particular, the block count is a declaration and
// no inference is made about the actual bounds of an unavailable volume.
func DecodeRecord(super, data []byte, opts RecordOptions) (DetachedRecord, error) {
	var zero DetachedRecord
	if !opts.IncludeLive {
		return zero, fmt.Errorf("%w: independent record needs explicit live metadata permission", c.ErrGrant)
	}
	if len(super) != 1024 || len(data) < 128 || len(data) > 65536 || opts.Number == 0 || opts.Number > math.MaxUint32 {
		return zero, f.ErrRange
	}
	g, p, e := decodeSuper(super, math.MaxInt64)
	if e != nil {
		return zero, e
	}
	if !p.Matched || p.Unsupported != "" || g.creatorOS != 0 || u16(super, 90) != 0 {
		return zero, fmt.Errorf("%w: expected a supported primary Linux ext4 superblock", f.ErrCorrupt)
	}
	if !g.metadata && !opts.AllowUnchecked {
		return zero, fmt.Errorf("%w: record checksum not stored", c.ErrGrant)
	}
	d := disk{geometry: g}
	if opts.Number > uint64(g.inodes) || int64(len(data)) != g.inodeSize {
		return zero, f.ErrRange
	}
	if d.systemInode(uint32(opts.Number)) {
		return zero, fmt.Errorf("%w: system inode", c.ErrGrant)
	}
	if !validInodeExtra(data) || emptyInode(data) {
		return zero, f.ErrCorrupt
	}
	in, e := d.decodeInode(int64(opts.Number), 0, data)
	if e != nil {
		return zero, e
	}
	if in.flags&(encryptedFlag|eaInodeFlag) != 0 || in.kind != modeFile && in.kind != modeDir {
		return zero, fmt.Errorf("%w: unsupported inode type", f.ErrCorrupt)
	}
	fields := observedFields(in, in.size)
	if opts.Details {
		fields.Details = d.details(data, fields)
	}
	if opts.Map {
		info := f.InodeGeometry{
			ClassicPointers: !g.extentMaps && !g.inlineData, CreatorOS: &g.creatorOS,
			BlockSize: g.block, Blocks: g.blocks, InodeSize: g.inodeSize,
		}
		if info.CanInspectPointers(fields) {
			m := observedPointers(data)
			if !m.ClassifyDetachedPointers(&info, fields) {
				return zero, f.ErrCorrupt
			}
			fields.Map = m
		} else {
			fields.Map = d.inspectRoot(data, in.flags)
		}
	}
	bits := 0
	if g.metadata {
		bits = 16
		if len(data) >= 132 && u16(data, 128) >= 4 {
			bits = 32
		}
	}
	return DetachedRecord{
		Format: "ext4-record/1", Driver: Driver{}.Spec(), Volume: g.id, Number: opts.Number,
		BlockSize: g.block, InodeSize: g.inodeSize, SuperSHA256: fmt.Sprintf("%x", sha256.Sum256(super)),
		RecordSHA256: fmt.Sprintf("%x", sha256.Sum256(data)), SuperCheck: inodeCheckStatus(g.metadata),
		RecordCheck: inodeCheckStatus(g.metadata), CheckBits: bits, Location: "unverified", Allocation: "unknown", Fields: fields,
	}, nil
}
