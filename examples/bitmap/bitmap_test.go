package bitmap_test

import (
	"context"
	"slices"
	"testing"

	"github.com/zorrozou/dre/pkg/cluster"
)

func TestIndependentByteAndBitOrder(t *testing.T) {
	// Two big-endian 16-bit words. Only the first 21 low-to-high
	// bit positions are meaningful. One run crosses the word boundary.
	layout := cluster.Bitmap{WordBytes: 2, BigEndian: true, Order: cluster.LSB0}
	type run struct {
		first, count int64
		set          bool
	}
	var got []run
	err := layout.Walk(context.Background(), []byte{0xc0, 0, 0xff, 0xf3}, 21, 4, func(first, count int64, set bool) error {
		got = append(got, run{first, count, set})
		return nil
	})
	want := []run{{0, 14, false}, {14, 4, true}, {18, 2, false}, {20, 1, true}}
	if err != nil || !slices.Equal(got, want) {
		t.Fatal(got, err)
	}
}
