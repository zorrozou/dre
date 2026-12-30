package xfs

import f "github.com/zorrozou/dre/pkg/fsdriver"

const sbNeedsRepair uint32 = 1 << 4

// A clean end of the log cannot lift a filesystem-wide repair warning.
// Keep ordinary inode, journal and explicit no-log reads available. Do
// not extend strong current, auxiliary stream or detached-record methods
// to this state implicitly. Keep this list aligned with scanner.file.
func (m methodSet) permitsRepairHints() bool {
	switch m {
	case 0, standard, journalOnly, withoutLog:
		return true
	}
	return false
}

func repairFinding() f.Finding {
	return f.Finding{
		Check: "XFS repair state", Result: "incomplete",
		Reason: "XFS NEEDSREPAIR set on the primary, allocation and versions may be inconsistent, paths are hints only",
	}
}

// Leave name history intact for the local structural checks. Reduce its
// authority only on the outgoing object, before filtering or saving it.
func markRepair(o *f.Object) {
	o.Evidence = append(o.Evidence, repairFinding())
	for i := range o.Links {
		l := &o.Links[i]
		l.Proven = false
		if l.Reason == "" {
			l.Reason = "XFS NEEDSREPAIR, name unconfirmed"
		} else {
			l.Reason = "XFS NEEDSREPAIR, name unconfirmed. " + l.Reason
		}
	}
}
