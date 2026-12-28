package engine

import c "github.com/zorrozou/dre/internal/contracts"

// A pair of short directory regions may share an inode. Multiple
// inodes can share one table block. No ordinary directory block or
// journal record may claim that block as its own directory payload.
func validInlineDirectoryPages(r *c.DirectoryReport, w c.Span, occupied map[int64]bool) bool {
	var stride int64
	owners := map[string]int{}
	records := map[int64]bool{}
	for i, p := range r.Pages {
		inline := p.Kind == "inline" || p.Kind == "inline-extra"
		a := p.InodeRecord
		if a == nil {
			if inline {
				return false
			}
			continue
		}
		if !inline || p.Journal != nil || p.Parent == "" || p.State != "active" || a.Length < 256 || a.Length > r.BlockSize || a.Length&(a.Length-1) != 0 || r.BlockSize%a.Length != 0 || a.Offset%a.Length != 0 || !w.Contains(*a) || !a.Contains(p.Span) || p.Length%4 != 0 || p.Offset%4 != 0 {
			return false
		}
		if stride != 0 && stride != a.Length {
			return false
		}
		stride = a.Length
		first, ok := owners[p.Owner]
		if p.Kind == "inline" {
			if ok || records[a.Offset] || p.Offset != a.Offset+44 || p.Length != 56 {
				return false
			}
			records[a.Offset] = true
			owners[p.Owner] = i
		} else {
			if !ok || i != first+1 || p.Offset < a.Offset+160 || p.Length < 8 {
				return false
			}
			prev := r.Pages[first]
			if *prev.InodeRecord != *a || prev.Generation != p.Generation || prev.Parent != p.Parent || prev.Checksum != p.Checksum {
				return false
			}
		}
		occupied[a.Offset-a.Offset%r.BlockSize] = true
	}
	if len(owners) != 0 {
		for _, p := range r.Pages {
			if p.InodeRecord == nil {
				if _, ok := owners[p.Owner]; ok && p.State == "active" {
					return false
				}
			}
		}
	}
	return true
}
