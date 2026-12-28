package job

import (
	c "github.com/zorrozou/dre/internal/contracts"
	"slices"
)

func validInodeMap(m *c.InodeMap, flags uint32, g *c.InodeGeometry) bool {
	if g.CreatorOS == nil || *g.CreatorOS != 0 || g.InodeSize < 128 {
		return false
	}
	const inline, extent = 0x10000000, 0x80000
	if m.Header == nil {
		if len(m.Slots) != 0 {
			return false
		}
		switch m.State {
		case "inline":
			return flags&(inline|extent) == inline
		case "invalid_header":
			return flags&(inline|extent) == extent
		case "unsupported":
			return true
		default:
			return false
		}
	}
	if flags&(inline|extent) != extent || len(m.Slots) != 4 {
		return false
	}
	check := *m
	check.Slots = slices.Clone(m.Slots)
	return check.ClassifySlots(uint64(g.Blocks)) && check.State == m.State && slices.Equal(check.Slots, m.Slots)
}
