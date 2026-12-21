package binary

import (
	"context"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/media/iso9660"
	"github.com/zorrozou/dre/internal/validate"
)

func ISO(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	s, e := window(ctx, v, off, q, "iso9660")
	if e != nil {
		return nil, e
	}
	s.anchor = iso9660.Primary
	h, ok, e := s.read(s.anchor, int64(len(iso9660.Signature)))
	if e != nil || !ok || string(h) != iso9660.Signature {
		return nil, e
	}
	set, ok, e := iso9660.Open(s.read, s.limit)
	if e != nil {
		return nil, e
	}
	if !ok {
		return s.result(s.anchor+int64(len(h)), "unbounded", "ISO descriptor set missing, unsupported, inconsistent or outside record limit")
	}
	return s.result(set.Main.Size, "structured", "ISO primary descriptor, paired byte orders, root bounds and terminator agree, no volume checksum")
}
