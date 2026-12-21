package contracts

// MemberDigest is a known SHA-256 of a logical filesystem input, never
// of the filename or descriptor. ID is "data" or an attachment ID.
type MemberDigest struct {
	ID     string `json:"id"`
	SHA256 string `json:"sha256"`
}

// VerifiedMember describes the precise bytes checked after authorization.
// The primary is rebased after any authorized subrange or partition selection.
type VerifiedMember struct {
	MemberDigest
	Bytes int64 `json:"bytes"`
}
