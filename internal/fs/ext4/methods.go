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
	return []string{"aggressive", "backup", "backup-gdt", "journal", "normal", "orphan", "prior-journal", "prior-orphan", "prior-orphan-log", "prior-unmount", "raw-leaves", "raw-tree"}
}
func (Driver) SelectMethods(names []string) (f.Driver, error) {
	if len(names) == 1 && (names[0] == "prior-journal" || names[0] == "prior-orphan" || names[0] == "prior-orphan-log" || names[0] == "prior-unmount") {
		return formerDriver{checkpoint: names[0] == "prior-orphan-log", orphans: names[0] == "prior-orphan", unmount: names[0] == "prior-unmount"}, nil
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
