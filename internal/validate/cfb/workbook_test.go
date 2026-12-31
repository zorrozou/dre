package cfb

import (
	"bytes"
	"errors"
	"io"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func TestStreamLayout(t *testing.T) {
	data := make([]byte, 8*512)
	for i := range data {
		data[i] = byte((i*13 + i/7) % 251)
	}
	for _, small := range []bool{true, false} {
		row := entry{size: 64*3 + 13, chain: []uint32{9, 0, 7, 8}}
		doc := compound{ctx: t.Context(), view: source(data, 0), max: 7, unit: 512, limit: int64(len(data)), root: []uint32{5, 2}}
		want := bytes.Join([][]byte{data[1600:1664], data[3072:3136], data[3520:3584], data[1536:1549]}, nil)
		if !small {
			data2 := append(bytes.Clone(data), data...)
			doc.view = source(data2, 0)
			doc.max = 15
			doc.limit = int64(len(data2))
			row.size = 4097
			row.chain = []uint32{9, 0, 7, 8, 6, 4, 3, 5, 11}
			want = nil
			for _, n := range row.chain {
				want = append(want, data2[(n+1)*512:(n+2)*512]...)
			}
			want = want[:row.size]
		}
		for _, size := range []int{1, 47, 64, 65, 511, 4096, 32768} {
			r := &streamReader{doc: &doc, row: &row}
			var got []byte
			for {
				buf := make([]byte, size)
				n, e := r.Read(buf)
				got = append(got, buf[:n]...)
				if e == io.EOF {
					break
				}
				if e != nil || n < 1 {
					t.Fatal(small, e)
				}
			}
			if !bytes.Equal(got, want) {
				t.Fatal(small, size, len(got))
			}
		}
		doc.view = source(append(bytes.Clone(data), data...), 1)
		_, e := io.ReadAll(&streamReader{doc: &doc, row: &row})
		if !errors.Is(e, c.ErrBudget) {
			t.Fatal(e)
		}
	}
}
