// Package validate describes a proposed exclusive end with its supporting evidence.
package validate

type Match struct {
	Anchor int64
	End    int64
	Codec  string
	Result string
	Reason string
}
