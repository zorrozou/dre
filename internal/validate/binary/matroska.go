package binary

import (
	"context"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

const MatroskaMagic = "\x1a\x45\xdf\xa3"

// Segment positions are relative to the first byte of the Segment data,
// not the file header. Keep references small and validate them against
// actual child boundaries, not marker-like bytes inside a packet.
func (r *mkvReader) seekHead(head ebElement, refs map[int64]uint32) bool {
	seen := false
	return r.children(head, func(entry ebElement) bool {
		if entry.id != 0x4dbb || len(refs) >= 65536 {
			return false
		}
		var id uint32
		offset := int64(-1)
		ok := r.children(entry, func(x ebElement) bool {
			switch x.id {
			case 0x53ab:
				if x.size() != 4 || id != 0 {
					return false
				}
				b := r.bytes(x.data, 4)
				if b == nil {
					return false
				}
				id = be.Uint32(b)
				return mkvTop(id)
			case 0x53ac:
				v, ok := r.number(x)
				if !ok || v > ebMax(8) || offset != -1 {
					return false
				}
				offset = int64(v)
				return true
			}
			return false
		})
		if !ok || offset < 0 || id == 0 || refs[offset] != 0 && refs[offset] != id {
			return false
		}
		refs[offset] = id
		seen = true
		return true
	}) && seen
}

func (r *mkvReader) segment(el ebElement) (last int64, complete bool) {
	var crc ebElement
	refs := make(map[int64]uint32)
	tops := make(map[int64]uint32)
	heads := 0
	for pos := el.data; pos < el.end; {
		x, ok := r.element(pos, el.end, false)
		if !ok {
			return last, false
		}
		if mkvTop(x.id) {
			if len(tops) >= 65536 {
				return last, r.stop("Matroska top-level count limit")
			}
			tops[pos-el.data] = x.id
		}
		switch x.id {
		case ebCRC:
			if pos != el.data || x.size() != 4 {
				return last, false
			}
			crc = x
		case ebVoid:
		case ebInfo:
			if r.seenInfo || !r.info(x) {
				return last, false
			}
			r.seenInfo = true
		case ebTracks:
			if r.seenTracks || !r.children(x, r.track) || len(r.tracks) == 0 {
				return last, false
			}
			r.seenTracks = true
		case ebCluster:
			if !r.seenInfo || !r.seenTracks {
				return last, r.stop("Matroska Cluster before Info or Tracks")
			}
			end, ok := r.cluster(x)
			if !ok {
				return last, false
			}
			if el.open && x.open && end == el.end {
				return last, false
			}
			x.end = end
			last = end
		case ebSeekHead:
			heads++
			if heads > 2 || !r.seekHead(x, refs) {
				return last, false
			}
		case ebCues, ebTags, ebAttachments, ebChapters:
			// Check their immediate framing. Do not interpret attachments or
			// count cue points as proof that media data can be decoded.
			if !r.children(x, func(child ebElement) bool {
				switch x.id {
				case ebCues:
					return child.id == 0xbb
				case ebTags:
					return child.id == 0x7373
				case ebAttachments:
					return child.id == 0x61a7
				default:
					return child.id == 0x45b9
				}
			}) {
				return last, false
			}
		default:
			return last, r.stop("unsupported top-level Matroska element")
		}
		pos = x.end
	}
	if el.open || last == 0 {
		return last, false
	}
	for offset, id := range refs {
		if tops[offset] != id {
			return last, r.reject("invalid Matroska seek target")
		}
	}
	return last, r.crc(crc, el.end)
}

// Matroska locates a contiguous, finite EBML document with a playable
// layout. The structural grade does not attest to decoded media.
func Matroska(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	s, err := window(ctx, v, off, q, "mkv")
	if err != nil {
		return nil, err
	}
	b, ok, err := s.read(0, 4)
	if err != nil || !ok || string(b) != MatroskaMagic {
		return nil, err
	}
	r := mkvReader{ebReader: ebReader{scope: s, maxSizeWidth: 8}, tracks: make(map[uint64]mkvTrack), ids: make(map[uint64]bool)}
	bad := func() ([]validate.Match, error) {
		if r.err != nil {
			return nil, r.err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if r.unsupported {
			return s.result(4, "unbounded", r.reason)
		}
		if r.reason == "" {
			r.reason = "invalid Matroska header, track, cluster or framing"
		}
		return s.result(4, "failed", r.reason)
	}
	h, ok := r.element(0, s.limit, false)
	if !ok || !r.header(h) {
		return bad()
	}
	pos := h.end
	var seg ebElement
	for {
		seg, ok = r.element(pos, s.limit, true)
		if !ok {
			return bad()
		}
		if seg.id != ebVoid {
			break
		}
		pos = seg.end
	}
	if seg.id != ebSegment {
		return bad()
	}
	last, complete := r.segment(seg)
	if r.err != nil || ctx.Err() != nil {
		return bad()
	}
	if seg.open {
		if last > 0 {
			return s.result(last, "prefix", "Matroska Segment end unavailable; only through the last delimited Cluster")
		}
		return s.result(4, "unbounded", "no delimited Cluster in open or truncated Matroska Segment")
	}
	if !complete {
		return bad()
	}
	return s.result(seg.end, "structured", "finite "+r.doc+" Segment, track references and block sizes agree; media not decoded")
}
