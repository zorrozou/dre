package ext4

import (
	"strings"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// The directory in i_block and its optional system.data value occupy
// separate record areas in one allocated inode. Never parse an entry
// across their boundary, even when the combined length looks plausible.
func (d *disk) inlineAreas(parent directory, in inode) ([]f.Span, error) {
	off, n, err := inline(in)
	if err != nil {
		return nil, err
	}
	if in.kind != modeDir || in.num != parent.num || in.links == 0 || in.dtime != 0 || !d.inlineData || d.systemInode(in.num) || in.flags&(inlineFlag|encryptedFlag|eaInodeFlag|extentFlag|0x1000) != inlineFlag || u32(in.bytes, 40) != parent.parent || in.size != 60+n || !consistentInlineValue(in, off, n) {
		return nil, f.ErrCorrupt
	}
	parts := []f.Span{{Offset: 44, Length: 56}}
	if n > 0 {
		parts = append(parts, f.Span{Offset: off, Length: n})
	}
	// Validate both areas before publishing links or observations. Slack
	// observations are separate and never counted as committed names.
	seen := map[string]bool{}
	for _, part := range parts {
		b := in.bytes[part.Offset:part.End()]
		for len(b) > 0 {
			ino, step, name, ok := d.entry(b)
			if !ok || int64(ino) > d.inodes {
				return nil, f.ErrCorrupt
			}
			if ino != 0 {
				if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") || seen[name] {
					return nil, f.ErrCorrupt
				}
				seen[name] = true
			}
			b = b[step:]
		}
	}
	return parts, nil
}

func (s *dirSurvey) inlinePage(parent directory, in inode, parts []f.Span) error {
	d := s.d
	loc := f.Span{Offset: in.loc, Length: d.inodeSize}
	for i, part := range parts {
		if e := s.room(); e != nil {
			return e
		}
		page := f.DirectoryPage{Span: f.Span{Offset: in.loc + part.Offset, Length: part.Length}, InodeRecord: &loc,
			Owner: inodeText(in.num), Parent: inodeText(parent.parent), Generation: inodeText(in.gen), State: "active", Kind: "inline", Checksum: "unavailable"}
		if i != 0 {
			page.Kind = "inline-extra"
		}
		if d.metadata {
			page.Checksum = "passed"
		}
		index := len(s.report.Pages)
		s.report.Pages = append(s.report.Pages, page)
		if e := s.rows(in.bytes[part.Offset:part.End()], index); e != nil {
			return e
		}
	}
	return nil
}

// Check the entire in-inode attribute directory. A system.data value
// cannot borrow bytes from another local value or from a name/header.
func consistentInlineValue(in inode, off, n int64) bool {
	b := in.bytes
	if len(b) < 136 || n < 0 || n%4 != 0 || n != 0 && (off%4 != 0 || n < 8 || off < 136 || off > int64(len(b))-n) {
		return false
	}
	header := 128 + int(u16(b, 128))
	if header%4 != 0 || header+4 > len(b) || u32(b, header) != 0xea020000 {
		return false
	}
	base := header + 4
	last := len(b)
	found := false
	for p := base; p+4 <= last; {
		if u32(b, p) == 0 {
			return found
		}
		if p+16 > last {
			return false
		}
		end := p + 16 + int(b[p])
		if end > last {
			return false
		}
		data := b[p+1] == 7 && string(b[p+16:end]) == "data"
		start := int64(base) + int64(u16(b, p+2))
		length := int64(u32(b, p+8))
		external := u32(b, p+4) != 0
		if data {
			if found || external || start != off || length != n {
				return false
			}
			found = true
		}
		if !external && length > 0 {
			if start%4 != 0 || start > int64(len(b))-length || !data && n > 0 && start < off+n && off < start+length {
				return false
			}
			last = min(last, int(start))
		}
		p = (end + 3) &^ 3
	}
	return false
}
