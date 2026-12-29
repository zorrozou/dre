package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/zorrozou/dre/pkg/dre"
)

// The FS05 JFFS2 image starts with a 12-byte clean marker followed by a
// directory entry. This filesystem has no UUID. Its volume ID incorporates
// the local view version. Reproduce the two IDs independently and require
// a one-to-one mapping. Never reuse IDs for an actual job on another host.
func bindFlash(w *reference, p dre.PlanSpec) error {
	if len(p.Request.Storage.Members) != 1 || p.View.Read.Length != 65536 || w.View.Read != p.View.Read || p.View.ID != w.View.ID || w.View.Version == "" || p.View.Version == "" {
		return errors.New("JFFS2 view")
	}
	f, e := os.Open(p.Request.Storage.Members[0].Path)
	if e != nil {
		return e
	}
	defer f.Close()
	var head [12]byte
	if _, e = f.ReadAt(head[:], 12); e != nil {
		return e
	}
	volume := func(v dre.ViewDescriptor) string {
		return fmt.Sprintf("jffs2-%x", sha256.Sum256([]byte(fmt.Sprintf("%s/%s/%d/%x", v.ID, v.Version, v.Read.Length, head))))
	}
	file := func(k dre.FileKey) string {
		b, _ := json.Marshal(k)
		return fmt.Sprintf("jffs2-%x", sha256.Sum256(b))
	}
	from, to := volume(w.View), volume(p.View)
	mapped := map[string]string{}
	used := map[string]bool{}
	for i := range w.Candidates {
		c := &w.Candidates[i]
		if c.File == nil || c.File.Key.Volume != from || c.ID != file(c.File.Key) || mapped[c.ID] != "" {
			return errors.New("JFFS2 reference identity")
		}
		c.File.Key.Volume = to
		id := file(c.File.Key)
		if used[id] {
			return errors.New("JFFS2 repeated identity")
		}
		used[id] = true
		mapped[c.ID] = id
		c.ID = id
	}
	for i := range w.Receipts {
		v := &w.Receipts[i]
		next := mapped[v.CandidateID]
		if next == "" {
			return errors.New("JFFS2 receipt identity")
		}
		v.File = strings.Replace(v.File, v.CandidateID, next, 1)
		v.CandidateID = next
	}
	return nil
}
