package ext4

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

type formerDriver struct {
	home       bool
	checkpoint bool
	orphans    bool
	target     *extentTarget
	unmount    bool
	prior      string
	current    u.Historian
}

var _ u.Reformatted = formerDriver{}
var _ f.PreparedDriver = formerDriver{}

func (formerDriver) Spec() f.Spec                     { return Driver{}.Spec() }
func (formerDriver) ValidateMembers(s []f.Slot) error { return (rawDriver{}).ValidateMembers(s) }
func (d formerDriver) WithCurrentVolume(id string, current u.Historian) (f.Driver, error) {
	if len(id) == 36 && id[8] == '-' && id[13] == '-' && id[18] == '-' && id[23] == '-' {
		id = strings.ReplaceAll(id, "-", "")
	}
	if current == nil || len(id) != 32 || id == strings.Repeat("0", 32) {
		return nil, f.ErrRange
	}
	if _, e := hex.DecodeString(id); e != nil {
		return nil, f.ErrRange
	}
	if d.checkpoint {
		if provider, ok := current.(u.WholeUnitHistory); ok {
			expanded := provider.WholeUnitHistory()
			if expanded == nil || expanded.Spec() != current.Spec() {
				return nil, f.ErrCorrupt
			}
			current = expanded
		}
	}
	d.prior = strings.ToLower(id)
	d.current = current
	return d, nil
}

type formerVolume struct {
	formerDriver
	currentProbe f.Probe
	initial      *u.InitialMap
	header       f.BackupLayout
	vol          f.Volume
	m            f.Member
}

// A secondary header for a smaller, previous volume can be present inside
// a larger new one. They share the start, never the allocation authority.
func (d formerDriver) survey(ctx context.Context, v f.Volume) (*formerVolume, f.Probe, error) {
	if err := ctx.Err(); err != nil {
		return nil, f.Probe{}, err
	}
	if d.current == nil || d.prior == "" {
		return nil, f.Probe{}, f.ErrRange
	}
	m, e := v.Single()
	if e != nil {
		return nil, f.Probe{}, e
	}
	p := f.Probe{Reason: "requested prior ext4 identity not found"}
	cp, e := d.current.Probe(ctx, v)
	if e != nil {
		return nil, f.Probe{}, e
	}
	var initial *u.InitialMap
	if d.target != nil || d.checkpoint || d.home {
		initial, e = u.VerifyInitial(ctx, d.current, v, cp)
		if e != nil {
			if !isolated(e) {
				return nil, p, e
			}
			p.Reason = "current initialization evidence damaged or incomplete"
			return nil, p, nil
		}
		if initial != nil {
			cp = initial.Probe()
		}
	}
	if !cp.Matched || cp.Unsupported != "" || cp.VolumeID == "" || cp.BlockSize <= 0 || !f.ValidText(cp.VolumeID, 256) {
		p.Reason = "current filesystem identity or geometry unavailable"
		return nil, p, nil
	}
	if strings.EqualFold(strings.ReplaceAll(cp.VolumeID, "-", ""), d.prior) {
		p.Reason = "current and previous identities coincide, use current recovery"
		return nil, p, nil
	}
	rows, e := f.SurveyBackups(ctx, Driver{}, v, 65536)
	if e != nil {
		return nil, f.Probe{}, e
	}
	for _, row := range rows {
		if row.VolumeID != d.prior {
			continue
		}
		p.Matched = true
		p.VolumeID = d.prior
		p.BlockSize = row.BlockSize
		p.Reason = fmt.Sprintf("prior ext4 %s, %d bytes, %d backup headers, layout SHA256 %s, current %s/%s %s", row.VolumeID, row.Size, len(row.Copies), row.LayoutSHA256, d.current.Spec().Name, d.current.Spec().Version, cp.VolumeID)
		switch {
		case row.Status == "conflict":
			p.Unsupported = "conflicting prior ext4 layouts"
		case row.Primary != nil:
			p.Unsupported = "prior identity still at primary location"
		case row.Status != "corroborated" || len(row.Copies) < 2:
			p.Unsupported = "two independent prior backup headers required"
		case row.Fields["journal_inode"] != 8:
			p.Unsupported = "prior internal journal required"
		default:
			return &formerVolume{formerDriver: d, currentProbe: cp, initial: initial, header: row, vol: v, m: m}, p, nil
		}
		return nil, p, nil
	}
	return nil, p, nil
}

func (d formerDriver) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	_, p, e := d.survey(ctx, v)
	return p, e
}
func (d formerDriver) Prepare(ctx context.Context, v f.Volume) (f.Probe, f.StartScanner, error) {
	old, p, e := d.survey(ctx, v)
	if e != nil || old == nil {
		return p, nil, e
	}
	return p, func(ctx context.Context) (f.Scanner, error) { return old.open(ctx, p) }, nil
}
func (d formerDriver) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	old, check, e := d.survey(ctx, v)
	if e != nil {
		return nil, e
	}
	if old == nil || check != p {
		return nil, f.ErrCorrupt
	}
	return old.open(ctx, p)
}

func (o *formerVolume) tables(ctx context.Context) (*disk, []byte, error) {
	var sb []byte
	for _, a := range o.header.Copies {
		b, ok, e := f.Exact(ctx, o.m.View, a.Offset, 1024)
		if e != nil {
			return nil, nil, e
		}
		if !ok || fmt.Sprintf("%x", sha256.Sum256(b)) != a.PageSHA256 || !checkedSuper(b) || u16(b, 90) != uint16(a.Slot) || b[253] > 1 {
			return nil, nil, f.ErrCorrupt
		}
		if sb == nil {
			sb = b
		} else if b[253] != sb[253] || !bytes.Equal(sb[268:336], b[268:336]) {
			return nil, nil, f.ErrCorrupt
		}
	}
	g, p, e := decodeSuper(sb, o.header.Size)
	if e != nil {
		return nil, nil, e
	}
	if !p.Matched || p.Unsupported != "" || g.id != o.prior || g.blocks*g.block != o.header.Size || g.journalInode != 8 || g.journalUUID != ([16]byte{}) || g.descSize != 64 && g.descSize != 32 ||
		!g.metadata || g.inodeSize < 160 || g.lastOrphan != 0 || g.orphanPresent {
		return nil, nil, f.ErrCorrupt
	}
	if int64(len(o.header.Copies))*g.groups*g.descSize > 128<<20 {
		return nil, nil, f.ErrBudget
	}
	t := &tableGeometry{slots: map[int64]bool{0: true}, reserved: int64(u16(sb, 206))}
	for i := int64(1); i < g.groups; i++ {
		if backupGroup(i, g, sb) {
			t.slots[i] = true
		}
	}
	g.tablesBackup = t
	d := &disk{geometry: g, member: o.m, reservedBlocks: make(map[int64]bool), cache: make(map[int64][]byte)}
	rows := make([]tableRow, g.groups)
	for i := range rows {
		rows[i].primary.invalid = true
	}
	for _, a := range o.header.Copies {
		slot := int64(a.Slot)
		if !t.slots[slot] {
			return nil, nil, f.ErrCorrupt
		}
		t.copies = append(t.copies, slot)
		why, e := d.tableRows(ctx, slot, rows)
		if e != nil {
			return nil, nil, e
		}
		if why != "" {
			return nil, nil, fmt.Errorf("%w: %s", f.ErrCorrupt, why)
		}
	}
	groups := make([]group, len(rows))
	for i, r := range rows {
		if r.checked < 2 || r.disagreement {
			return nil, nil, f.ErrCorrupt
		}
		groups[i] = r.replica
	}
	if !d.tableRanges(groups) {
		return nil, nil, f.ErrCorrupt
	}
	d.installGroups(groups)
	return d, sb, nil
}

// s_jnl_blocks is a backup of the inode's 60-byte mapping followed by
// i_size_high and i_size_lo. Only complete, shallow extent roots qualify.
// Never substitute the current inode 8 or its bitmaps after a reformat.
func (d *disk) formerLogRuns(ctx context.Context, sb []byte) ([]f.Run, error) {
	if len(sb) != 1024 || sb[253] > 1 || u32(sb, 328) != 0 {
		return nil, f.ErrCorrupt
	}
	root := sb[268:328]
	n := int(u16(root, 2))
	size := int64(u32(sb, 332))
	if u16(root, 0) != 0xf30a || n < 1 || n > 4 || u16(root, 4) != 4 || u16(root, 6) != 0 || size < 1024*d.block || size > 131072*d.block || size%d.block != 0 {
		return nil, f.ErrCorrupt
	}
	var runs []f.Run
	var cursor int64
	for i := 0; i < n; i++ {
		row := root[12+i*12:]
		start := int64(u32(row, 0))
		count := int64(u16(row, 4))
		block := int64(u32(row, 8)) | int64(u16(row, 6))<<32
		if start != cursor || count < 1 || count > 32768 || block <= 0 || block > d.blocks-count || count > size/d.block-cursor {
			return nil, f.ErrCorrupt
		}
		for _, r := range runs {
			if block*d.block < r.Physical+r.Length && r.Physical < (block+count)*d.block {
				return nil, f.ErrCorrupt
			}
		}
		for j := int64(0); j < count; j++ {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if d.metadataBlock(block + j) {
				return nil, f.ErrCorrupt
			}
		}
		runs = append(runs, f.Run{Span: f.Span{Offset: start * d.block, Length: count * d.block}, State: f.Data, Physical: block * d.block, Member: d.member.ID})
		cursor += count
	}
	if cursor*d.block != size {
		return nil, f.ErrCorrupt
	}
	return runs, nil
}

func (o *formerVolume) checkLogAllocation(ctx context.Context, runs []f.Run) (string, error) {
	in := u.PriorFile{Key: f.Key{Volume: o.prior, Object: "8"}, Size: runs[len(runs)-1].End()}
	for _, r := range runs {
		in.Extents = append(in.Extents, u.PriorExtent{Span: r.Span, Physical: r.Physical})
	}
	_, span, e := u.NormalizePrior(in)
	if e != nil {
		return "", e
	}
	if o.initial != nil {
		if o.target == nil && !o.checkpoint && !o.home {
			return "", f.ErrCorrupt
		}
		free, e := o.initial.CheckFree(ctx, o.vol, u.Query{Member: o.m.ID, Span: span}, in, 1<<19)
		if e != nil {
			return "", e
		}
		if !free {
			return "current initial allocation does not confirm the entire prior log free", nil
		}
		return "", nil
	}
	report, e := u.InspectPrior(ctx, o.current, o.vol, u.Query{Member: o.m.ID, Span: span}, in, 1<<19)
	if e != nil {
		return "", e
	}
	if report.Probe != o.currentProbe || report.Prior == nil {
		return "", f.ErrCorrupt
	}
	if a := report.Prior; a.VerifyContent != in.Size {
		return fmt.Sprintf("current volume cannot clear prior journal, %d occupied, %d history, %d unknown bytes", a.CurrentUse, a.HistoryUse, a.Unknown), nil
	}
	return "", nil
}

func (o *formerVolume) open(ctx context.Context, p f.Probe) (f.Scanner, error) {
	list := &f.ObjectList{Issues: []f.Finding{{Check: "prior ext4 identity", Result: "historical", Reason: p.Reason}}}
	method := "prior journal"
	if o.orphans || o.checkpoint || o.home {
		method = "prior orphan file"
	}
	stop := func(why string, e error) (f.Scanner, error) {
		if e != nil && !isolated(e) && !errors.Is(e, jbd2.ErrUnsupported) {
			return nil, e
		}
		list.Objects = nil
		list.Issues = append(list.Issues, f.Finding{Check: method, Result: "unavailable", Reason: why})
		return list, nil
	}
	d, sb, e := o.tables(ctx)
	if e != nil {
		return stop("prior group tables or journal backups unavailable or conflicting", e)
	}
	runs, e := d.formerLogRuns(ctx, sb)
	if e != nil {
		return stop("unsupported or overlapping prior journal mapping", e)
	}
	if o.orphans {
		if e = o.recoverOrphans(ctx, d, sb, runs, list); e != nil {
			return stop(e.Error(), e)
		}
		return list, nil
	}
	if o.home && (o.initial == nil || o.current.Spec().Name != "ext4") {
		return stop("checked replacement ext4 initial state required", nil)
	}
	if why, e := o.checkLogAllocation(ctx, runs); e != nil {
		return stop("current allocation check unavailable", e)
	} else if why != "" {
		return stop(why, nil)
	}
	allocation := "current allocation and history checked"
	if o.initial != nil {
		allocation = "initial allocation free, no verified write history, independent digest required"
		why := "; only a matching independent expected file is eligible"
		if (o.checkpoint || o.home) && o.target == nil {
			allocation = "initial allocation free, write history not verified, nonempty candidates limited to fragments"
			why = "; explicit partial review only for nonempty content"
		}
		list.Issues = append(list.Issues, f.Finding{Check: "current allocation history", Result: "unknown", Reason: o.initial.Reason() + why})
	}
	size := runs[len(runs)-1].End()
	v, e := o.vol.Map("former-log", size, runs)
	if e != nil {
		return stop("unavailable prior journal ranges", e)
	}
	header, ok, e := f.Exact(ctx, v, 0, 1024)
	if e != nil {
		return stop("unreadable prior journal header", e)
	}
	be := binary.BigEndian
	if !ok || int64(be.Uint32(header[16:])) != size/d.block || be.Uint32(header[20:]) != 1 || be.Uint32(header[64:]) != 1 || be.Uint32(header[40:])&16 == 0 {
		return stop("prior log length, checksum feature or owner count", nil)
	}
	if o.home {
		if e = o.homeOrphans(ctx, d, sb, runs, v, list); e != nil {
			return stop(e.Error(), e)
		}
		return list, nil
	}
	ix, e := jbd2.Scan(ctx, v, sb[104:120], d.block, uint64(d.blocks))
	if e != nil {
		return stop("unsupported or corrupt prior JBD2 metadata", e)
	}
	tail, e := jbd2.CheckClosedTail(ctx, v, d.block, be.Uint32(header[24:]), ix, o.unmount)
	if e != nil && o.unmount && o.target != nil && ix.Head == 0 && errors.Is(e, f.ErrCorrupt) {
		tail, e = jbd2.CheckMissingHead(ctx, v, d.block, be.Uint32(header[24:]), ix)
	}
	if e != nil {
		return stop("incomplete or unanchored prior journal", e)
	}
	list.Issues = append(list.Issues, f.Finding{Check: "prior log tail", Result: tail.Basis, Reason: fmt.Sprintf("last transaction %d, header sequence %d, header head %d, next observed slot %d, unused slots verified zero %d", ix.Transactions[0].Sequence, be.Uint32(header[24:]), ix.Head, tail.Next, tail.Empty)})
	h := &history{view: v, index: ix, mapping: runs}
	if e = h.buildPages(ctx, d.id); e != nil {
		return stop("invalid history window", e)
	}
	evidence := f.Finding{Check: "prior JBD2", Result: "corroborated", Reason: fmt.Sprintf("journal mapping SHA256 %x, %d bytes in %d extents, %s, %d transactions %d through %d, head %d", sha256.Sum256(sb[268:336]), size, len(runs), allocation, len(ix.Transactions), ix.Transactions[len(ix.Transactions)-1].Sequence, ix.Transactions[0].Sequence, ix.Head)}
	list.Issues = append(list.Issues, evidence)
	if o.checkpoint {
		if e = o.committedOrphans(ctx, d, sb, h, list); e != nil {
			return stop(e.Error(), e)
		}
		return list, nil
	}
	if e = o.enumerateFormer(ctx, d, h, list); e != nil {
		return stop("prior deletion evidence unavailable", e)
	}
	return list, nil
}
