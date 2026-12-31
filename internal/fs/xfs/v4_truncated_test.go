package xfs

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// Artificial sectors, no candidate data or usable log. Two copies in
// the real prefix independently encode the root. The log ends at 80 KiB.
func classicPrefix() []byte {
	x := secondaries()
	copy(x[:1536], x[toyStride:toyStride+1536])
	for i := 0; i < 4; i++ {
		h := x[i*toyStride:]
		be.PutUint16(h[100:], 0x3424)
		clear(h[208:512])
		agf := h[512:1024]
		clear(agf[64:])
		agi := h[1024:1536]
		clear(agi[296:])
		for _, a := range [][]byte{agf, agi} {
			be.PutUint32(a[8:], uint32(i))
		}
		be.PutUint32(agf[16:], 1)
		be.PutUint32(agf[20:], 2)
		be.PutUint32(agf[28:], 1)
		be.PutUint32(agf[32:], 1)
		be.PutUint32(agi[20:], 3)
		be.PutUint32(agi[24:], 1)
		for j := 40; j < 296; j += 4 {
			be.PutUint32(agi[j:], 0xffffffff)
		}
	}
	return x
}
func chooseClassicPrefix(t testing.TB) truncatedDriver {
	t.Helper()
	d, err := (Driver{}).SelectMethods([]string{"v4-truncated"})
	if err != nil || d.(u.MemberScope).AcceptAllocation(f.Slot{ID: "data", Role: "data", Size: 4 * toyStride}) {
		t.Fatal(d, err)
	}
	return d.(truncatedDriver)
}

func TestV4TruncatedSurvey(t *testing.T) {
	d := chooseClassicPrefix(t)
	ctx := t.Context()
	x := classicPrefix()
	n := 0
	for _, origin := range []int{0, 512, toyStride} {
		for _, end := range []int{1, 511, 512, 1535, 1536, toyStride - 1, toyStride, 2*toyStride + 1535, 2*toyStride + 1536, 80*1024 - 1, 80 * 1024, 3 * toyStride, 3*toyStride + 1, 3*toyStride + 511, 3*toyStride + 512, 3*toyStride + 1535, 3*toyStride + 1536, len(x) - 1, len(x)} {
			data := append([]byte(nil), x[:end]...)
			clear(data[:min(origin, end)])
			v, _ := testGroups(t, data)
			p, start, err := d.Prepare(ctx, v)
			ready := end >= 80*1024 && end < len(x)
			if err != nil || (start != nil) != ready || (p.Matched && p.Unsupported == "") != ready {
				t.Fatal(origin, end, p, err)
			}
			n++
			if !ready {
				continue
			}
			if !strings.Contains(p.Reason, "captured V4 superblocks SHA256 ") || strings.Contains(p.Reason, "group zero excluded") != (origin == toyStride) ||
				strings.Contains(p.Reason, "unpaired sector") != (end >= 3*toyStride+512 && end < 3*toyStride+1536) {
				t.Fatal(origin, end, p)
			}
			s, err := start(ctx)
			if err != nil || s == nil {
				t.Fatal(origin, end, p, err)
			}
			batch, err := s.Next(ctx, 0, 20)
			if err != nil || !batch.Done || len(batch.Objects) != 0 {
				t.Fatal(batch, err)
			}
			if _, err = d.Open(ctx, v, p); err != nil {
				t.Fatal(p, err)
			}
			canceled, cancel := context.WithCancel(ctx)
			cancel()
			if _, err = start(canceled); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if _, err = d.Open(canceled, v, p); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		}
	}
	fmt.Println("V4 prefix bounds", n)
}

func TestV4TruncatedRecheck(t *testing.T) {
	d := chooseClassicPrefix(t)
	ctx := t.Context()
	x := classicPrefix()
	n := 0
	for _, end := range []int{3 * toyStride, 3*toyStride + 512, 3*toyStride + 1536, len(x) - 1} {
		v, _ := testGroups(t, x[:end])
		p, start, err := d.Prepare(ctx, v)
		if err != nil || start == nil {
			t.Fatal(end, p, err)
		}
		for i := 0; i < 4; i++ {
			for _, field := range []int{32, 116, 128, 512 + 11, 1024 + 11} {
				at := i*toyStride + field
				if at >= end {
					continue
				}
				x[at] ^= 1
				if _, err = start(ctx); !errors.Is(err, f.ErrCorrupt) {
					t.Fatal(end, at, err)
				}
				if _, err = d.Open(ctx, v, p); !errors.Is(err, f.ErrCorrupt) {
					t.Fatal(end, at, err)
				}
				x[at] ^= 1
				n++
			}
		}
		if _, err = start(ctx); err != nil {
			t.Fatal(err)
		}
	}
	x[3*toyStride+32] ^= 1
	v, _ := testGroups(t, x[:3*toyStride+512])
	p, _, err := d.Prepare(ctx, v)
	if err != nil || p.Matched && p.Unsupported == "" {
		t.Fatal(err, p)
	}
	fmt.Println("V4 prefix rechecked", n)
}

// Only the readable end, first sector of a cut-off final triple, and
// fully captured triples count. No access to the virtual tail can turn
// an incomplete log or header set into a file.
func FuzzV4Truncated(fz *testing.F) {
	for _, bound := range []int{80*1024 - 1, 80 * 1024, 3*toyStride + 511, 3*toyStride + 512, 3*toyStride + 1535, 3*toyStride + 1536, 4*toyStride - 1} {
		fz.Add(uint32(bound), byte(3), uint16(400))
	}
	x := classicPrefix()
	fz.Fuzz(func(t *testing.T, bound uint32, slot byte, where uint16) {
		d := chooseClassicPrefix(t)
		end := int(bound) % len(x)
		if end == 0 {
			end = 1
		}
		skip := int(slot % 4)
		at := skip*toyStride + int(where%1536)
		var gaps []f.Span
		if skip != 0 && at < end {
			gaps = []f.Span{{Offset: int64(at), Length: 1}}
		}
		v, _ := testGroups(t, x[:end], gaps...)
		state, err := d.inspect(t.Context(), v, shortGeometry{})
		need := skip*toyStride+1536 <= end || skip*toyStride+512 <= end && at%toyStride < 512
		yes := end >= 80*1024 && (len(gaps) == 0 || !need)
		if err != nil || (state.address != nil) != yes {
			t.Fatal(end, at, yes, state.proof, err)
		}
		if yes {
			if len(state.layout.remaining) != 4 || state.layout.remaining[3] != (end >= 3*toyStride+1536) {
				t.Fatal(end, state.layout.remaining)
			}
			if _, ok, err := f.Exact(t.Context(), state.member.View, int64(end-1), 2); err != nil || ok {
				t.Fatal(ok, err)
			}
		}
	})
}
