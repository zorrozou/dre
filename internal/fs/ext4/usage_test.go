package ext4

import (
	"math/rand"
	"testing"

	u "github.com/zorrozou/dre/pkg/usage"
)

func TestAllocationTransitions(t *testing.T) {
	rng := rand.New(rand.NewSource(182))
	for trial := 0; trial < 300; trial++ {
		before, after := make([]byte, 32), make([]byte, 32)
		rng.Read(before)
		rng.Read(after)
		n := rng.Intn(257)
		mapped := make([]u.Kind, n)
		e := bitmapTransitions(before, after, int64(n), func(start, count int64, k u.Kind) error {
			if count < 1 || start < 0 || start+count > int64(n) {
				t.Fatal("invalid bounds")
			}
			for j := start; j < start+count; j++ {
				if mapped[j] != "" {
					t.Fatal("overlap")
				}
				mapped[j] = k
			}
			return nil
		})
		if e != nil {
			t.Fatal(e)
		}
		for i, actual := range mapped {
			was := (before[i/8] >> (i % 8)) & 1
			now := (after[i/8] >> (i % 8)) & 1
			var expected u.Kind
			if now > was {
				expected = u.Claimed
			}
			if now < was {
				expected = u.Released
			}
			if expected != actual {
				t.Fatal(trial, i, actual, expected)
			}
		}
	}
}
