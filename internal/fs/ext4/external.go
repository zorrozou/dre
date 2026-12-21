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

// Advertise the topology without opening a member. The host device number
// s_journal_dev is never interpreted as a path or an index in this set.
func (Driver) ValidateMembers(slots []f.Slot) error {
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

func (s *scanner) attachJournal(ctx context.Context, h *history) (string, error) {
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
	h.external = m.ID
	h.source = fmt.Sprintf("member %s, journal UUID %x and sole user %s verified", m.ID, d.journalUUID, d.id)
	return "", nil
}
