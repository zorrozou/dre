package fsdriver

import "github.com/zorrozou/dre/internal/content"

type Section = content.Section
type Column = content.Column
type AddressMap = content.AddressMap

// MapSections constructs a read-only extent or stripe map using the members
// already authorized for this volume. The logical range may start at a
// nonzero filesystem address. MapSections and Walk do not read payload bytes.
func (v Volume) MapSections(id string, logical Span, sections []Section) (*AddressMap, error) {
	inputs := make(map[string]content.MapMember, len(v.members))
	for _, m := range v.members {
		inputs[m.ID] = content.MapMember{Size: m.Size, Version: m.Version, View: m.View}
	}
	return content.NewAddressMap(Descriptor{ID: id, Kind: "sections", Version: v.version, Read: logical}, inputs, sections)
}
