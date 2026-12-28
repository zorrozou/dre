package xfs

import (
	"testing"
)

func TestPhaseChoice(t *testing.T) {
	for _, names := range [][]string{{"current", "no-log"}, {"no-log", "journal"}, {"no-log", "residue"}, {"current", "residue-trim"}, {"current", "journal"}, {"journal", "journal"}, {"journal", "backup"}, {"standard", "journal"}, {"current", "current"}, {"no-log", "no-log"}} {
		if _, e := (Driver{}).SelectMethods(names); e == nil {
			t.Fatal(names)
		}
	}
	for _, want := range []struct {
		names []string
		mode  methodSet
		live  bool
	}{
		{[]string{"current"}, currentOnly, true},
		{[]string{"no-log"}, withoutLog, true},
		{[]string{"journal"}, journalOnly, false},
		{[]string{"journal", "residue"}, journalOnly | rawResidue, false},
		{[]string{"residue-trim", "journal"}, journalOnly | estimatedResidue, false},
		{[]string{"standard"}, standard, false},
	} {
		d, e := (Driver{}).SelectMethods(want.names)
		if e != nil || d.(Driver).methods != want.mode || d.(Driver).RequiresLiveGrant() != want.live {
			t.Fatal(want, e)
		}
	}
}

// The class is decided from the actual slot, not from the requested
// phase. Pending retirements must never cross into a live-only list.
func FuzzSelectedPhases(t *testing.F) {
	for i := 0; i < 64; i++ {
		t.Add(uint8(i%8), uint8(i/8))
	}
	t.Fuzz(func(t *testing.T, phase, b uint8) {
		m := []methodSet{standard, standard | rawResidue, currentOnly, withoutLog, journalOnly, journalOnly | estimatedResidue, estimatedResidue, rawResidue}[phase%8]
		free := b&1 != 0
		gone := free && b&2 != 0
		active := b&4 != 0
		pending := !free && active && b&8 != 0
		examined := m.examineSlot(free, gone, active)
		got := examined && (gone || m.acceptVersion(free, pending))
		var want bool
		switch {
		case gone:
			want = m == rawResidue || m == estimatedResidue || m == standard|rawResidue || m == journalOnly|estimatedResidue
		case free || pending:
			want = m == standard || m == standard|rawResidue || m == journalOnly || m == journalOnly|estimatedResidue
		default:
			want = m == standard || m == standard|rawResidue || m == currentOnly || m == withoutLog
		}
		if got != want {
			t.Fatalf("phase %d state %d got %v want %v", m, b, got, want)
		}
	})
}

func TestNoLogEvidence(t *testing.T) {
	if got := noLogFinding(); got.Check == "" || got.Result != "skipped" {
		t.Fatal(got)
	}
}
