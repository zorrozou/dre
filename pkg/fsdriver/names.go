package fsdriver

import "github.com/zorrozou/dre/pkg/names"

// Named sets the path on a link whose other fields describe the disk record.
// A literal address can still be unproven (e.g. a stale ancestor). This helper
// can only reduce the caller's proof, never upgrade it.
func Named(link Link, path names.Path) Link {
	link.Path = path.String()
	link.Original = path.Original()
	if !path.Exact() {
		link.Proven = false
		link.Reason += ", substituted display component, original bytes recorded"
	}
	return link
}
