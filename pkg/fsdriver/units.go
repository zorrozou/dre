package fsdriver

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/zorrozou/dre/internal/content"
)

const DefaultExpansion int64 = 256 << 20
const MaxUnitBytes = content.MaxUnit

func (v Volume) unit(id string, u Unit, historical bool) (View, error) {
	if len(u.Codec) > 32 || len(u.Inputs) < 1 || len(u.Inputs) > 256 || u.DecodedSize > MaxUnitBytes {
		return nil, ErrRange
	}
	parts := make([]content.Segment, 0, len(u.Inputs))
	var length int64
	for _, span := range u.Inputs {
		m, ok := v.Member(span.Member)
		if !ok || span.Length <= 0 || span.Length > MaxUnitBytes-length || span.Physical < 0 || span.Physical > m.Size-span.Length {
			return nil, ErrRange
		}
		seg := content.Segment{Logical: Span{Offset: length, Length: span.Length}, State: Data, Historical: historical, Parent: m.View, Physical: span.Physical}
		if m.View == nil {
			seg.State = Missing
			seg.Physical = 0
			seg.Reason = "compressed member missing"
		}
		parts = append(parts, seg)
		length += span.Length
	}
	token, _ := json.Marshal(struct {
		Unit
		Version    string
		Historical bool
	}{u, v.version, historical})
	sum := sha256.Sum256(token)
	version := "unit/1/" + hex.EncodeToString(sum[:])
	stored, err := content.NewMapped(Descriptor{ID: id + "/encoded", Kind: "encoded", Version: version, Read: Span{Length: length}}, parts)
	if err != nil {
		return nil, err
	}
	return content.NewUnit(Descriptor{ID: id + "/unit", Version: version, Read: Span{Length: u.DecodedSize}}, stored, u)
}
