package engine

import (
	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"testing"
)

func TestDirectoryParentsScope(t *testing.T) {
	q := c.Request{InspectDirectories: true, IncludeLiveDirectories: true}
	p := c.DirectoryPage{State: "active"}
	valid := c.DirectoryEntry{Kind: "directory", Evidence: "row", Target: "allocated"}
	for _, key := range []string{"allowed", "deleted", "page", "negative", "released", "file", "slack", "logged", "live", "other"} {
		req, page, entry := q, p, valid
		switch key {
		case "deleted":
			entry.Target = "deleted"
			entry.Kind = "file"
			entry.Evidence = "slack"
		case "page":
			entry.Page = 1
		case "negative":
			entry.Page = -1
		case "released":
			page.State = "released"
		case "file":
			entry.Kind = "file"
		case "slack":
			entry.Evidence = "slack"
		case "logged":
			page.Journal = &c.DirectoryJournal{}
		case "live":
			req.IncludeLive = true
		case "other":
			req.InspectDirectories = false
		}
		a := &c.DirectoryReport{Pages: []c.DirectoryPage{page}, Entries: []c.DirectoryEntry{valid, entry}}
		opt := f.DirectoryOptions{Limit: 9}
		allowed := key == "allowed" || key == "deleted"
		if directoryScope(req, a, &opt) != allowed || opt.IncludeLive != allowed || opt.Limit != 9 {
			t.Fatal(key, opt)
		}
	}
}
