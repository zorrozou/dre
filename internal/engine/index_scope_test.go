package engine

import (
	"github.com/zorrozou/dre/internal/job"
	"strings"
	"testing"
)

func TestScopedInventoryBinding(t *testing.T) {
	id := strings.Repeat("b", 64)
	base := id + "." + strings.Repeat("c", 64)
	input := strings.Repeat("d", 64)
	current := scopedIndexID(base, input)
	if !strings.HasPrefix(current, id+".") || !job.ValidID(current[len(id)+1:]) {
		t.Fatal(current)
	}
	for _, bad := range []string{base, scopedIndexID(base, input[1:]+"a"), scopedIndexID(base[:len(base)-1]+"b", input), scopedIndexID("e"+base[1:], input)} {
		if bad == current {
			t.Fatal("different index or working set matched")
		}
	}
}
