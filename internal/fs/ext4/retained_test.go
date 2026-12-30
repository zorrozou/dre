package ext4

import (
	"testing"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestRetainedJournalCoveragePerBatch(t *testing.T) {
	evidence := func(check, reason string) f.Object {
		return f.Object{Evidence: []f.Finding{{Check: check, Result: "unknown", Reason: reason}}}
	}
	independent := []f.Object{{}, evidence("journal", "unrelated"), evidence("geometry", "gap")}
	affected := append([]f.Object{evidence("journal", "gap")}, independent...)
	s := &scanner{retainedJournal: true}
	if s.historyGap(affected) {
		t.Fatal("unread history")
	}
	s.history = &history{problem: "gap"}
	if s.historyGap(affected) {
		t.Fatal("other journal problem")
	}
	for _, h := range []*history{
		{problem: "gap", missingChain: true},
		{problem: "gap", index: jbd2.Index{Unreadable: 1}},
	} {
		s.history = h
		if !s.historyGap(affected) || s.historyGap(independent) || s.historyGap(nil) || !s.historyGap(affected) {
			t.Fatal("batch coverage changed with scan order")
		}
		s.retainedJournal = false
		if s.historyGap(affected) {
			t.Fatal("unexpected gap outside ordinary journal recovery")
		}
		s.retainedJournal = true
	}
}
