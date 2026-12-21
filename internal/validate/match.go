// Package validate describes a proposed exclusive end with its supporting evidence.
package validate

type Match struct {
	End    int64
	Codec  string
	Result string
	Reason string
}
