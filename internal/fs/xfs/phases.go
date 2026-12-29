package xfs

import f "github.com/zorrozou/dre/pkg/fsdriver"

// RequiresLiveGrant distinguishes an explicit live-only stage from a
// mixed scan. It does not change the engine's independent delivery grant.
func (cfg Driver) RequiresLiveGrant() bool {
	return cfg.methods == linkTargets || cfg.methods == userAttributes || cfg.methods == currentOnly || cfg.methods == withoutLog
}

func noLogFinding() f.Finding {
	return f.Finding{Check: "XFS log inspection", Result: "skipped", Reason: "explicit on-disk salvage only; no transaction or retirement check, names and current version not confirmed"}
}

// A committed retirement may still have an allocated on-disk slot.
// Classify it only after validating the committed preimage. Never treat
// a slot as residue just because the user selected a different phase.
func (m methodSet) examineSlot(free, stale, active bool) bool {
	if stale {
		return free && m&(rawResidue|estimatedResidue) != 0
	}
	if free {
		return m&(standard|journalOnly) != 0
	}
	return m&(standard|currentOnly|withoutLog|beforeTruncate) != 0 || active && m&journalOnly != 0
}

func (m methodSet) acceptVersion(free, pending bool) bool {
	if free || pending {
		return m&(standard|journalOnly) != 0
	}
	return m&(standard|currentOnly|withoutLog) != 0
}
