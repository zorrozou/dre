package contracts

import "slices"

const CaptureVersion = "+capture/1"

// CaptureDigest is an external claim for exactly one member's physical Read
// window. Batch and Source identify the acquisition, not the chosen LV.
type CaptureDigest struct {
	Batch  string `json:"batch"`
	Source string `json:"source"`
	SHA256 string `json:"sha256"`
}

// CaptureMatch records a byte-for-byte digest match. The batch and source
// labels are caller assertions, not proof of simultaneous acquisition.
type CaptureMatch struct {
	Member string `json:"member"`
	Read   Span   `json:"read"`
	CaptureDigest
}

// Clone detaches the variable-size fields when proposing a derived graph.
func (m MemberSpec) Clone() MemberSpec {
	m.Gaps = slices.Clone(m.Gaps)
	if m.Capture != nil {
		pin := *m.Capture
		m.Capture = &pin
	}
	return m
}
