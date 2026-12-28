package ext4

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// The candidate header is allowed to describe its own location only.
// Confirm all expected positions independently before using its geometry.
func backupGroup(i int64, g geometry, b []byte) bool {
	if i <= 0 || i >= g.groups {
		return false
	}
	if u32(b, 92)&0x200 != 0 {
		return i == int64(u32(b, 0x24c)) || i == int64(u32(b, 0x250))
	}
	if u32(b, 100)&1 == 0 || i == 1 {
		return true
	}
	for _, n := range []int64{3, 5, 7} {
		x := i
		for x%n == 0 {
			x /= n
		}
		if x == 1 {
			return true
		}
	}
	return false
}

// Fixed-length fields only. Ignore counters, mount information, state,
// copy number and checksum. Do not use any backup as an orphan ledger.
func fixedGeometry(b []byte) []byte {
	return bytes.Join([][]byte{b[:8], b[20:44], b[72:80], b[84:90], b[92:120],
		b[206:232], b[254:256], b[260:268], b[336:340], b[372:374], b[576:584],
		b[0x24c:0x254], b[0x26c:0x274], b[0x280:0x284]}, nil)
}
func checkedSuper(b []byte) bool {
	return len(b) == 1024 && u16(b, 56) == 0xef53 && u32(b, 100)&0x400 != 0 && b[0x175] == 1 && rawCRC(math.MaxUint32, b[:1020]) == u32(b, 1020)
}

func secondaryGeometry(ctx context.Context, m f.Member) (geometry, f.Probe, error) {
	return (Driver{}).checkSecondary(ctx, m, 0, nil)
}
func (cfg Driver) checkSecondary(ctx context.Context, m f.Member, at int64, save *int64) (geometry, f.Probe, error) {
	var g geometry
	p := f.Probe{Reason: "no self-locating checksummed ext4 backup"}
	stop := func(reason string) (geometry, f.Probe, error) {
		if p.Matched {
			p.Unsupported = reason
		} else {
			p.Reason = reason
		}
		return geometry{}, p, nil
	}
	fail := func(err error) (geometry, f.Probe, error) { return geometry{}, f.Probe{}, err }
	if m.Size < 3072 {
		return stop("volume too short for ext4 backups")
	}
	primary, ok, e := f.Exact(ctx, m.View, 1024, 1024)
	if e != nil {
		return fail(e)
	}
	var primaryKey []byte
	if ok && cfg.recoverGDT && checkedSuper(primary) {
		_, pp, err := decodeSuper(primary, m.Size)
		if err != nil {
			return fail(err)
		}
		p = pp
		if pp.Unsupported != "" || u16(primary, 90) != 0 || u16(primary, 58)&3 != 1 || u32(primary, 232) != 0 || u32(primary, 100)&0x10000 != 0 {
			return stop("primary ext4 header is not a supported clean geometry")
		}
		primaryKey = fixedGeometry(primary)
	} else if ok {
		if u16(primary, 56) == 0xef53 {
			if checkedSuper(primary) || u32(primary, 100)&0x400 == 0 || primary[0x175] != 1 {
				_, p, e = decodeSuper(primary, m.Size)
				if e != nil {
					return fail(e)
				}
				return stop("primary header present, use its own recovery path")
			}
		} else if u16(primary, 56) != 0 {
			return stop("unrecognized data in primary magic")
		}
	}
	var key, seed []byte
	conflict := false
	plan := f.PagePlan{Sizes: []int64{1024}, Marker: []byte{0x53, 0xef}, Offset: 56, MaxHits: 1 << 20}
	visit := func(page f.PageCandidate) error {
		b := page.Bytes
		if page.Offset < 2048 || !checkedSuper(b) {
			return nil
		}
		candidate, h, err := decodeSuper(b, m.Size)
		if err != nil {
			return err
		}
		if h.Unsupported != "" || candidate.groups > 65536 || candidate.blocks*candidate.block != m.Size {
			return nil
		}
		group := int64(u16(b, 90))
		if !backupGroup(group, candidate, b) || page.Offset != (candidate.first+group*candidate.bpg)*candidate.block {
			return nil
		}
		if key == nil {
			g, p = candidate, h
			if save != nil {
				*save = page.Offset
			}
			seed = bytes.Clone(b)
			key = fixedGeometry(b)
			p.Reason = "self-locating ext4 backup header"
		} else if !bytes.Equal(key, fixedGeometry(b)) {
			conflict = true
		}
		return nil
	}
	if at == 0 {
		_, e = f.WalkPages(ctx, m.View, f.Span{Length: m.Size}, plan, visit)
	} else {
		if at < 2048 || at%1024 != 0 || at > m.Size-1024 {
			return fail(f.ErrRange)
		}
		b, valid, err := f.Exact(ctx, m.View, at, 1024)
		if err != nil {
			return fail(err)
		}
		if !valid {
			return fail(f.ErrCorrupt)
		}
		e = visit(f.PageCandidate{Span: f.Span{Offset: at, Length: 1024}, Number: at / 1024, Bytes: b})
	}
	if e != nil {
		return fail(e)
	}
	if key == nil {
		return stop(p.Reason)
	}
	if primaryKey != nil && !bytes.Equal(key, primaryKey) {
		return stop("primary and backup ext4 geometries conflict")
	}
	if conflict {
		return stop("conflicting ext4 backup identities or layouts")
	}
	if g.journalInode != 8 || g.journalUUID != ([16]byte{}) || g.lastOrphan != 0 || g.orphanPresent || bytes.Equal(seed[104:120], make([]byte, 16)) ||
		u32(seed, 28) != u32(seed, 24) || u32(seed, 36) != uint32(g.bpg) {
		return stop("requires a conventional internal journal and unambiguous ext4 metadata")
	}
	if u32(seed, 92)&0x200 != 0 {
		first, last := int64(u32(seed, 0x24c)), int64(u32(seed, 0x250))
		if first == last || first <= 0 || last <= 0 || first >= g.groups || last >= g.groups {
			return stop("invalid sparse_super2 backup pair")
		}
	}
	var positions []f.GeometryCopy
	for i := int64(1); i < g.groups; i++ {
		if backupGroup(i, g, seed) {
			positions = append(positions, f.GeometryCopy{Slot: uint64(i), Span: f.Span{Offset: (g.first + i*g.bpg) * g.block, Length: 1024}})
		}
	}
	misplaced := false
	result, e := f.CheckGeometry(ctx, m.View, positions, 2, func(_ context.Context, loc f.GeometryCopy, b []byte) ([]byte, string, error) {
		if !checkedSuper(b) {
			return nil, "invalid backup magic or checksum", nil
		}
		if uint64(u16(b, 90)) != loc.Slot {
			misplaced = true
		}
		fields := fixedGeometry(b)
		if !bytes.Equal(key, fields) {
			conflict = true
		}
		return fields, "", nil
	})
	if e != nil {
		return fail(e)
	}
	if misplaced {
		return stop("ext4 backup group number does not match its location")
	}
	if result.Conflict || conflict {
		return stop("conflicting checksummed ext4 backup fields")
	}
	if result.LayoutSHA256 == "" {
		return stop("fewer than two corroborating ext4 backup groups")
	}
	if cfg.recoverGDT {
		if g.descSize != 32 && g.descSize != 64 {
			return stop("unsupported group descriptor width")
		}
		t := &tableGeometry{reserved: int64(u16(seed, 206)), slots: map[int64]bool{0: true}}
		for _, pos := range positions {
			t.slots[int64(pos.Slot)] = true
		}
		for _, proof := range result.Proofs {
			if proof.Verdict == f.ReplicaChecked {
				t.copies = append(t.copies, int64(proof.Copy.Slot))
			}
		}
		if len(t.copies) < 2 || int64(len(t.copies))*g.groups*g.descSize > 128<<20 {
			return stop("insufficient or excessive group table copies")
		}
		g.tablesBackup = t
	}
	var groups []uint64
	for _, proof := range result.Proofs {
		if proof.Verdict == f.ReplicaChecked && len(groups) < 16 {
			groups = append(groups, proof.Copy.Slot)
		}
	}
	p.Reason = fmt.Sprintf("ext4 backup geometry, %d/%d checked, groups include %v, blocks %d, first %d, blocks per group %d, inodes %d, inodes per group %d, inode size %d, layout SHA256 %s, primary state unknown", result.Usable, len(positions), groups, g.blocks, g.first, g.bpg, g.inodes, g.ipg, g.inodeSize, result.LayoutSHA256)
	if cfg.recoverGDT {
		state := "unknown"
		if primaryKey != nil {
			state = "clean, agrees with copies"
		}
		p.Reason = strings.TrimSuffix(p.Reason, ", primary state unknown") + ", primary state " + state + ", group table recovery requested"
	}
	return g, p, nil
}

// A secondary superblock can be older than the allocation bitmaps and
// may have had its state and needs-recovery flags cleared at creation.
// Require independent evidence in the current descriptor table, root
// directory and journal before accepting any object.
func (s *scanner) secondaryReady(ctx context.Context) (string, error) {
	d := s.d
	for _, n := range []int64{2, int64(d.journalInode)} {
		ok, e := d.allocation(ctx, (n-1)/d.ipg, (n-1)%d.ipg, true)
		if e != nil && !isolated(e) {
			return "", e
		}
		if !ok || e != nil {
			return "root or journal allocation is not verified", nil
		}
	}
	root, e := d.inodeAt(ctx, 2)
	if e != nil && !isolated(e) {
		return "", e
	}
	if e != nil || root.kind != modeDir || root.dtime != 0 || root.links == 0 || root.flags&(inlineFlag|encryptedFlag|0x1000) != 0 ||
		root.size < d.block || root.size%d.block != 0 {
		return "unsupported or unverified root inode", nil
	}
	runs, e := d.mapping(ctx, root)
	if e != nil && !isolated(e) {
		return "", e
	}
	if e != nil || len(runs) == 0 || runs[0].Offset != 0 || runs[0].Length < d.block || runs[0].State != f.Data {
		return "unverified root mapping", nil
	}
	b, e := d.read(ctx, runs[0].Physical, d.block)
	if e != nil && !isolated(e) {
		return "", e
	}
	if e != nil || len(b) < 12 {
		return "unavailable root directory", nil
	}
	body, tail := b[:len(b)-12], b[len(b)-12:]
	if u32(tail, 0) != 0 || u16(tail, 4) != 12 || tail[6] != 0 || tail[7] != 0xde || u32(tail, 8) != rawCRC(root.seed, body) {
		return "invalid root directory checksum", nil
	}
	for _, want := range []string{".", ".."} {
		n, lenRow, name, ok := d.entry(body)
		if !ok || n != 2 || name != want {
			return "invalid root directory identity", nil
		}
		body = body[lenRow:]
	}
	h, e := s.journal(ctx)
	if e != nil && !isolated(e) && !errors.Is(e, jbd2.ErrUnsupported) {
		return "", e
	}
	if e != nil || h == nil || h.view == nil || h.problem != "" {
		return "unavailable or inconsistent internal journal", nil
	}
	if s.tableJournal != nil && !slices.Equal(s.tableJournal, h.mapping) {
		return "final journal mapping conflicts with descriptor evidence", nil
	}
	header, available, e := f.Exact(ctx, h.view, 0, 1024)
	if e != nil {
		return "", e
	}
	if !available || binary.BigEndian.Uint32(header[40:])&16 == 0 || binary.BigEndian.Uint32(header[64:]) != 1 {
		return "checksummed single-owner JBD2 header required", nil
	}
	return "", nil
}
