package ext4

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const journalRole = "ext4-journal"

var _ f.MultiDevice = Driver{}

// On ext4 a journal provides evidence about allocations on the main
// filesystem. It does not have allocation groups of its own.
func (Driver) AcceptAllocation(slot f.Slot) bool { return !slot.Missing && slot.Role != journalRole }

// Keep orphan, fast-commit and expected-extent methods single-member.
// An empty method mask is used by the isolated catalog only.
func (cfg Driver) deviceReplay() bool {
	return cfg.replay && !cfg.fastCommit && !cfg.backup && cfg.target == nil && (cfg.methods == journalMethod || cfg.methods == 0)
}

// Advertise the topology without opening a member. The host device number
// s_journal_dev is never interpreted as a path or an index in this set.
func (cfg Driver) ValidateMembers(slots []f.Slot) error {
	if cfg.replay && len(slots) != 1 && !cfg.deviceReplay() {
		return f.ErrRange
	}
	if len(slots) < 1 || len(slots) > 2 {
		return f.ErrRange
	}
	var data, log bool
	for _, m := range slots {
		if m.Size <= 0 || m.ID == "" {
			return f.ErrRange
		}
		switch {
		case m.ID == "data" && m.Role == "data" && !m.Missing && !data:
			data = true
		case m.ID != "data" && m.Role == journalRole && !log:
			log = true
		default:
			return f.ErrRange
		}
	}
	if !data {
		return f.ErrRange
	}
	return nil
}

func dataMember(v f.Volume) (f.Member, error) {
	members := v.Members()
	if len(members) == 1 {
		if members[0].Role == journalRole {
			return f.Member{}, f.ErrRange
		}
		return v.Single()
	}
	var slots []f.Slot
	for _, m := range members {
		slots = append(slots, f.Slot{ID: m.ID, Role: m.Role, Missing: m.View == nil, Size: m.Size})
	}
	if e := (Driver{}).ValidateMembers(slots); e != nil {
		return f.Member{}, e
	}
	m, _ := v.Member("data")
	return m, nil
}
func journalMember(v f.Volume) (f.Member, bool) {
	for _, m := range v.Members() {
		if m.Role == journalRole && m.ID != "data" {
			return m, true
		}
	}
	return f.Member{}, false
}

func (s *scanner) mapJournalDevice(ctx context.Context, h *history) (string, error) {
	d := s.d
	m, ok := journalMember(s.vol)
	if !ok || m.View == nil {
		return "required external journal member absent", nil
	}
	raw, ok, e := f.Exact(ctx, m.View, 1024, 1024)
	if e != nil {
		return "", e
	}
	if !ok {
		return "external journal device header unavailable", nil
	}
	if u16(raw, 56) != 0xef53 || u32(raw, 96) != 8 || u32(raw, 92) != 0 || u32(raw, 100)&^uint32(0x400) != 0 {
		return "not a supported ext4 journal device", nil
	}
	if u32(raw, 100)&0x400 != 0 && (raw[0x175] != 1 || rawCRC(math.MaxUint32, raw[:1020]) != u32(raw, 1020)) {
		return "external journal device checksum mismatch", nil
	}
	if !bytes.Equal(raw[104:120], d.journalUUID[:]) {
		return "external journal UUID mismatch", nil
	}
	if u32(raw, 24) > 6 || int64(1024)<<u32(raw, 24) != d.block {
		return "external journal block size mismatch", nil
	}
	blocks := int64(u32(raw, 4))
	if blocks < 4 || blocks > m.Size/d.block {
		return "external journal device truncated", nil
	}
	size := blocks * d.block
	h.mapping = []f.Run{{Span: f.Span{Length: size}, Member: m.ID, State: f.Data}}
	h.view, e = s.vol.Map("external-journal", size, h.mapping)
	if e != nil {
		return "", e
	}
	return "", nil
}

func (h *history) bindDevice(d *disk) {
	h.external = h.mapping[0].Member
	h.source = fmt.Sprintf("member %s, journal UUID %x and sole user %s verified", h.external, d.journalUUID, d.id)
}

func (s *scanner) attachJournal(ctx context.Context, h *history) (string, error) {
	why, e := s.mapJournalDevice(ctx, h)
	if e != nil || why != "" {
		return why, e
	}
	d := s.d
	fsID, e := hex.DecodeString(d.id)
	if e != nil {
		return "", e
	}
	h.index, e = jbd2.ScanExternal(ctx, h.view, d.journalUUID[:], fsID, d.block, uint64(d.blocks))
	switch {
	case errors.Is(e, jbd2.ErrOwner):
		return "external journal user does not match this filesystem", nil
	case errors.Is(e, jbd2.ErrUnsupported):
		return "external journal active or unsupported", nil
	case errors.Is(e, f.ErrGap):
		return "external journal block unavailable", nil
	case errors.Is(e, f.ErrCorrupt):
		return "invalid external journal header or ring", nil
	case e != nil:
		return "", e
	}
	h.bindDevice(d)
	return "", nil
}

// The journal UUID and sole-user entry identify a filesystem but not a
// particular copy of it. Match the latest committed slot, including the
// extended inode, before accepting history from a separate device. Compare
// only this slot. Neighbouring inodes can have changed independently.
func (h *history) terminalSlot(now inode, block int64, ch change, page []byte) f.Finding {
	out := f.Finding{Check: "external terminal inode", Result: "conflict", Reason: "latest logged inode slot differs from data member"}
	// In replay mode this compares with the selected overlay, not
	// an independent on-disk witness. The latter is checked separately
	// against the original volume by corroborate.
	if h.pinned {
		out.Check = "external replay inode"
		out.Reason = "selected inode differs from the retained log"
	}
	if block <= 0 || now.loc < 0 || len(now.bytes) < 128 || int64(len(page)) != block || ch.order < 0 || ch.order >= len(h.index.Transactions) || ch.ref.Target != uint64(now.loc/block) {
		return out
	}
	at := now.loc % block
	if block-at < int64(len(now.bytes)) || !bytes.Equal(page[at:at+int64(len(now.bytes))], now.bytes) {
		return out
	}
	out.Result = "matched"
	where := "data member"
	if h.pinned {
		where = "selected view"
	}
	out.Reason = fmt.Sprintf("inode %d, %d bytes at %s offset %d equal latest committed slot in transaction %d journal block %d", now.num, len(now.bytes), where, now.loc, h.index.Transactions[ch.order].Sequence, ch.ref.LogBlock)
	return out
}

func (h *history) checkExternalTerminal(ctx context.Context, now inode, block int64) (f.Finding, error) {
	n := uint64(now.loc / block)
	records := h.byBlock[n]
	if len(records) == 0 || h.blocked(n, records[0].order) {
		return f.Finding{Check: "external terminal inode", Result: "unavailable", Reason: "no current committed inode slot"}, nil
	}
	ch := records[0]
	b, _, e := h.read(ctx, ch.ref, block)
	if e != nil {
		return f.Finding{}, e
	}
	return h.terminalSlot(now, block, ch, b), nil
}
