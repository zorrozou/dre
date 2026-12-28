package catalog

import (
	"path"
	"strings"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/safefs"
)

// WholeName is the single naming decision for export, budgets and
// offline receipt checking. An unconfirmed alias must not let a hidden
// name escape the approved directory.
func WholeName(q c.Request, x *c.Candidate) string {
	fallback := x.ID + ".bin"
	if !q.PortableNames || x.File == nil || x.Disposition != "mapped" || x.Grade != "mapped" || x.File.Fragment != nil || x.File.Unresolved != "" || x.AssumedZero != 0 || x.File.Key.Object == "" || x.File.Size != x.Readable || x.File.RequirePartial || !Allowed(q, *x.File) || x.ID != FileID(x.Driver, x.File.Key) {
		return fallback
	}
	best := ""
	for _, link := range x.File.Links {
		if !Confirmed(link) || q.Directory != "" && !strings.HasPrefix(link.Path, q.Directory+"/") {
			continue
		}
		if best == "" || link.Path < best {
			best = link.Path
		}
	}
	if best == "" {
		return fallback
	}
	return safefs.ReadableName(x.ID, path.Base(best), x.File.Key.Stream)
}
