package driver

import c "github.com/zorrozou/dre/internal/contracts"

// Window selects the class of the actual checker. A hit with an indexed
// trailer is checked against the footer search budget. Stream validators
// walk a sequence of bytes or records forward. Fixed-address probes and
// length fields retain their regular record limit.
func (d Driver) Window(q c.Request) (c.ValidationWindow, bool) {
	f := q.CarveFilter
	if f == nil || !f.ValidBlockLimits() || d.Blocks != nil {
		return c.ValidationWindow{}, false
	}
	kind := "stream"
	blocks := f.MaxStreamBlocks
	if d.Footer != "" || d.Name == "jpeg" || d.Name == "png" || d.Name == "gif" {
		kind = "footer"
		blocks = f.MaxFooterSearchBlocks
	} else {
		switch d.Name {
		case "gzip", "zlib", "bzip2", "xz", "lzma", "zstd", "lzop", "lz4",
			"cpio", "rar", "ar", "tar", "translog", "translog-hint", "binlog",
			"mp3", "flv", "ogg", "tiff", "class":
		default:
			return c.ValidationWindow{}, false
		}
	}
	if blocks == 0 {
		return c.ValidationWindow{}, false
	}
	return c.ValidationWindow{Driver: d.Name, Kind: kind, Bytes: min(q.MaxRecord, blocks*f.BlockSize)}, true
}

func Windows(ds []Driver, q c.Request) ([]c.ValidationWindow, error) {
	f := q.CarveFilter
	if f == nil {
		return nil, nil
	}
	if !f.ValidBlockLimits() {
		return nil, c.ErrRange
	}
	var out []c.ValidationWindow
	var stream, footer bool
	for _, d := range ds {
		if w, ok := d.Window(q); ok {
			out = append(out, w)
			stream = stream || w.Kind == "stream"
			footer = footer || w.Kind == "footer"
		}
	}
	if f.MaxStreamBlocks > 0 && !stream || f.MaxFooterSearchBlocks > 0 && !footer {
		return nil, c.ErrGrant
	}
	return out, nil
}
