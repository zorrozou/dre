package ext4

import f "github.com/zorrozou/dre/pkg/fsdriver"

type methodSet uint8

const (
	currentMethod methodSet = 1 << iota
	journalMethod
	orphanMethod
	aggressiveMethod
	defaultMethods = currentMethod | journalMethod | orphanMethod
)

var _ f.MethodSelector = Driver{}

func (Driver) Methods() []string {
	return []string{"aggressive", "backup", "backup-gdt", "fast-commit", "journal", "normal", "orphan", "prior-journal", "prior-orphan", "prior-orphan-home", "prior-orphan-log", "prior-unmount", "raw-gzip-leaves", "raw-gzip-tree", "raw-leaves", "raw-tree", "raw-zip-leaves", "raw-zip-tree", "replay", "replay-empty", "replay-journal", "replay-orphan", "replay-points"}
}
func (Driver) SelectMethods(names []string) (f.Driver, error) {
	if len(names) == 1 {
		switch names[0] {
		case "raw-gzip-tree", "raw-gzip-leaves":
			return rawDriver{format: priorGZIP, leaves: names[0] == "raw-gzip-leaves"}, nil
		case "raw-zip-tree", "raw-zip-leaves":
			return rawDriver{format: priorZIP, leaves: names[0] == "raw-zip-leaves"}, nil
		case "fast-commit":
			return Driver{replay: true, fastCommit: true, methods: journalMethod}, nil
		case "replay-points":
			return replayCatalog{Driver{replay: true}}, nil
		case "replay":
			return Driver{replay: true, methods: journalMethod | orphanMethod}, nil
		case "replay-empty":
			return Driver{replay: true, emptyOnly: true, methods: journalMethod}, nil
		case "replay-journal":
			return Driver{replay: true, methods: journalMethod}, nil
		case "replay-orphan":
			return Driver{replay: true, methods: orphanMethod}, nil
		case "prior-journal":
			return formerDriver{}, nil
		case "prior-unmount":
			return formerDriver{unmount: true}, nil
		case "prior-orphan":
			return formerDriver{orphans: true}, nil
		case "prior-orphan-log":
			return formerDriver{checkpoint: true}, nil
		case "prior-orphan-home":
			return formerDriver{home: true}, nil
		}
	}
	if len(names) == 1 && (names[0] == "backup" || names[0] == "backup-gdt") {
		return backupDriver{Driver{methods: currentMethod | journalMethod, backup: true, recoverGDT: names[0] == "backup-gdt"}}, nil
	}
	if len(names) == 1 && (names[0] == "raw-tree" || names[0] == "raw-leaves") {
		return rawDriver{leaves: names[0] == "raw-leaves"}, nil
	}
	var methods methodSet
	for _, n := range names {
		var m methodSet
		switch n {
		case "aggressive":
			m = aggressiveMethod
		case "normal":
			m = currentMethod
		case "journal":
			m = journalMethod
		case "orphan":
			m = orphanMethod
		default:
			return nil, f.ErrRange
		}
		if methods&m != 0 {
			return nil, f.ErrRange
		}
		methods |= m
	}
	if methods == 0 {
		return nil, f.ErrRange
	}
	return Driver{methods: methods}, nil
}
