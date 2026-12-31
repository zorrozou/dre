package content

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	c "github.com/zorrozou/dre/internal/contracts"
	"io"
	"sync"
	"testing"
)

func TestFragmentedScratch(t *testing.T) {
	if m, e := NewFragmentedJobMeter(0, map[string]int64{"": 1}); e == nil || m != nil {
		t.Fatal(e)
	}
	var sizes = []int{1, 511, 512, 513, 1024, 4096, 16384, minScratch - 1, minScratch, maxScratch, maxScratch + 1}
	for _, n := range sizes {
		m, e := NewFragmentedJobMeter(0, map[string]int64{"member": 1 << 40})
		if e != nil {
			t.Fatal(e)
		}
		expect := n
		if n < 512 || n > maxScratch {
			expect = 0
		}
		var first *byte
		for _, mode := range []string{"warm", "short", "stop", "fail", "panic", "finish"} {
			pos := 0
			abort := errors.New("abort")
			v := scratchSource(t, m, scratchRead(func(b []byte, at int64) (int, error) {
				if int64(pos) != at || cap(b) != len(b) || len(b) != n-pos {
					t.Fatal(n, len(b), cap(b), at)
				}
				if pos == 0 {
					if bytes.Count(b, []byte{0}) != len(b) {
						t.Fatal("dirty buffer", mode, n)
					}
					if first == nil {
						first = &b[0]
					} else if expect > 0 && first != &b[0] {
						t.Fatal("no reuse", mode, n)
					}
				}
				for k := range b {
					b[k] = 77
				}
				switch mode {
				case "fail":
					return 0, context.DeadlineExceeded
				case "short":
					if n > 1 && at == 0 {
						return 1, io.ErrUnexpectedEOF
					}
				}
				return len(b), nil
			}), int64(n))
			before := m.ReadBytes()
			read := func() (err error) {
				defer func() {
					if a := recover(); a != nil {
						if a != abort || mode != "panic" {
							panic(a)
						}
						err = abort
					}
				}()
				return v.Read(t.Context(), v.desc.Read, func(p Piece) error {
					if p.Offset != int64(pos) || cap(p.Bytes) != len(p.Bytes) || bytes.Count(p.Bytes, []byte{77}) != len(p.Bytes) {
						t.Fatal(p.Extent)
					}
					pos += len(p.Bytes)
					switch mode {
					case "panic":
						panic(abort)
					case "stop":
						return abort
					}
					return nil
				})
			}
			e = read()
			want := n
			if mode == "fail" {
				want = 0
			}
			if (e != nil) != (mode == "panic" || mode == "stop" || mode == "fail") || pos != want || m.ReadBytes()-before != int64(want) {
				t.Fatal(n, mode, e, pos, want, m.ReadBytes()-before)
			}
			b := m.scratch.spare
			if cap(b) != expect || bytes.Count(b[:cap(b)], []byte{0}) != cap(b) {
				t.Fatal("spare", mode, n, cap(b))
			}
		}
	}
	// A larger buffer may be lent to a nested reader only after it returns.
	const n = 4096
	m, e := NewFragmentedJobMeter(n+709, nil)
	if e != nil {
		t.Fatal(e)
	}
	a := scratchSource(t, m, bytes.NewReader(bytes.Repeat([]byte{37}, n)), n)
	b := scratchSource(t, m, bytes.NewReader(bytes.Repeat([]byte{42}, n)), n)
	if e = a.Read(t.Context(), a.desc.Read, func(p Piece) error {
		k := 0
		err := b.Read(t.Context(), b.desc.Read, func(q Piece) error {
			if &p.Bytes[0] == &q.Bytes[0] || bytes.Count(q.Bytes, []byte{42}) != 709 || cap(q.Bytes) != 709 {
				t.Fatal(q.Extent)
			}
			k++
			return nil
		})
		if k != 1 || !errors.Is(err, c.ErrBudget) || bytes.Count(p.Bytes, []byte{37}) != n {
			t.Fatal(k, err, p.Extent)
		}
		return nil
	}); e != nil || !m.Denied() || m.ReadBytes() != n+709 {
		t.Fatal(e, m.ReadBytes())
	}

	const workers, rounds = 8, 256
	m, e = NewFragmentedJobMeter(0, nil)
	if e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	for i := range workers {
		data := bytes.Repeat([]byte{byte(i + 1)}, 512+i*117)
		v := scratchSource(t, m, bytes.NewReader(data), int64(len(data)))
		wg.Go(func() {
			for range rounds {
				if e := v.Read(t.Context(), v.desc.Read, func(p Piece) error {
					if !bytes.Equal(p.Bytes, data) || cap(p.Bytes) != len(data) {
						return errors.New("cross-reader data")
					}
					return nil
				}); e != nil {
					t.Error(e)
					return
				}
			}
		})
	}
	wg.Wait()
	if m.ReadBytes() != workers*rounds*512+workers*(workers-1)/2*rounds*117 {
		t.Fatal(m.ReadBytes())
	}
	fmt.Println("IO01d spare", len(sizes), 6, n, 709, workers*rounds)
}
