package main

import (
	"flag"
	"strconv"

	"github.com/zorrozou/dre/pkg/dre"
)

// Reject empty and repeated values instead of silently broadening a query.
func directoryHints(fs *flag.FlagSet) *dre.DirectoryHintFilter {
	h := new(dre.DirectoryHintFilter)
	bind := func(key, usage string, dst *string) {
		fs.Func("hint-"+key, usage, func(v string) error {
			if v == "" || *dst != "" {
				return dre.ErrRange
			}
			*dst = v
			return nil
		})
	}
	bind("name", "exact UTF-8 name component from directory evidence", &h.Name)
	bind("name-contains", "literal UTF-8 bytes within a recorded name", &h.NameContains)
	bind("folder-contains", "literal UTF-8 bytes within one observed ancestor directory name", &h.FolderContains)
	bind("name-hex", "raw bytes of one component, in hexadecimal", &h.NameHex)
	bind("parent", "parent identifier of the diagnostic row", &h.Parent)
	bind("under", "strict descendants of an observed directory ID in the displayed chain", &h.Under)
	bind("chain", "diagnostic chain: rooted, gapped or detached", &h.Chain)
	bind("object", "object identifier of the diagnostic row", &h.Object)
	bind("kind", "file, directory or unknown", &h.Kind)
	bind("state", "active or released directory page, allocated, deleted or untracked entry", &h.State)
	bind("name-source", "observed, root, generated or conflict", &h.NameSource)
	bind("evidence", "match a row supported by row, slack or journal evidence", &h.Evidence)
	bind("gap-target", "target of the name in one saved directory gap (requires gap reason, object and snapshot)", &h.GapTarget)
	bind("gap-reason", "reason from the selected directory gap", &h.GapReason)
	bind("gap-object", "object ID from the selected directory gap", &h.GapObject)
	fs.Func("hint-gap-of", "same incomplete-path group as this zero-based observation (requires --snapshot)", func(s string) error {
		n, err := strconv.ParseUint(s, 10, 15)
		if err != nil || h.GapOf != nil || strconv.FormatUint(n, 10) != s {
			return dre.ErrRange
		}
		ref := int(n)
		h.GapOf = &ref
		return nil
	})
	return h
}
