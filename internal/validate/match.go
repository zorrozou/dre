// Package validate describes a proposed exclusive end with its supporting evidence.
package validate

// Back allows a trailing record to identify an earlier start. It is
// relative to the scanner's candidate origin, not to the source volume.
// Anchor is relative to the resulting file and remains valid for both
// embedded and fixed-offset signatures.
type Match struct {
	Back   int64
	Anchor int64
	End    int64
	Codec  string
	Result string
	Reason string
}
