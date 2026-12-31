package dre_test

import (
	"context"
	"errors"
	"github.com/zorrozou/dre/pkg/dre"
	"strings"
	"testing"
)

func TestDirectorySnapshot(t *testing.T) {
	id := strings.Repeat("a", 64)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if p, err := dre.QueryDirectorySnapshot(ctx, "", id, "", dre.DirectoryTreeQuery{}); !errors.Is(err, context.Canceled) || p.Snapshot != "" || p.JobID != "" || len(p.Entries) != 0 {
		t.Fatal(p, err)
	}
	for _, pair := range [][2]string{{"", ""}, {"abc", ""}, {id, "broken"}, {id, strings.Repeat("A", 64)}} {
		if p, err := dre.QueryDirectorySnapshot(t.Context(), "", pair[0], pair[1], dre.DirectoryTreeQuery{}); !errors.Is(err, dre.ErrRange) || p.JobID != "" {
			t.Fatal(pair, p, err)
		}
	}
}
