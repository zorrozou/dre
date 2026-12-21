package md

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

func mdPair(t *testing.T, level int, source []byte, short bool) []Input {
	t.Helper()
	var inputs []Input
	const offset = 128 * 512
	for i, name := range []string{"a", "b"} {
		b := super()
		put := func(p int, v uint32) { binary.LittleEndian.PutUint32(b[p:], v) }
		put(72, uint32(level))
		n := len(source)
		if level == 0 {
			n /= 2
			put(88, 2)
		}
		put(80, uint32(n/512))
		put(136, uint32(n/512))
		put(160, uint32(i))
		put(168, uint32(200+i))
		put(216, checksum(b[:260], 216))
		image := make([]byte, offset+n+65536)
		copy(image[4096:], b)
		if level == 1 {
			copy(image[offset:], source)
		} else {
			for j := 0; j < n; j += 1024 {
				at := 2*j + i*1024
				copy(image[offset+j:], source[at:at+1024])
			}
		}
		size := int64(len(image))
		if short && i == 0 {
			image = image[:offset+n/2]
		}
		v, err := content.NewSource(bytes.NewReader(image), name, c.ViewDescriptor{ID: name, Version: "1", Read: c.Span{Length: size}}, nil, 67, 0)
		if err != nil {
			t.Fatal(err)
		}
		inputs = append(inputs, Input{ID: name, View: v})
	}
	return inputs
}
func TestDirectVolumeEquivalence(t *testing.T) {
	original := make([]byte, 32<<10)
	for i := range original {
		original[i] = byte((i*73 + i/97) % 251)
	}
	ctx := context.Background()
	d := c.ViewDescriptor{ID: "md", Version: "test"}
	for _, level := range []int{0, 1} {
		for _, short := range []bool{false, true} {
			if level == 0 && short {
				continue
			}
			in := mdPair(t, level, original, short)
			in[0], in[1] = in[1], in[0]
			v, proof, e := Open(ctx, d, in, c.MDOptions{}, 0)
			if e != nil || proof.Length != int64(len(original)) {
				t.Fatal(level, short, proof, e)
			}
			if level == 0 {
				proof.Zones[0].Slots[0] = 1
			}
			proof.Inventory.Arrays[0].Members[0] = "invalid"
			in[0] = Input{}
			for at := 0; at < len(original); at += 1079 {
				n := min(len(original)-at, 3201)
				if at == 0 {
					n = len(original)
				}
				b, ok, e := content.Exact(ctx, v, int64(at), int64(n))
				if e != nil || !ok || !bytes.Equal(b, original[at:at+n]) {
					t.Fatal(level, short, at, n, e)
				}
			}
			if !errors.Is(v.Read(ctx, c.Span{Offset: 1, Length: int64(len(original))}, nil), c.ErrRange) {
				t.Fatal("bounds")
			}
			ctx2, cancel := context.WithCancel(ctx)
			cancel()
			if !errors.Is(v.Read(ctx2, c.Span{Length: 1}, nil), context.Canceled) {
				t.Fatal("cancellation")
			}
			stop := errors.New("stop")
			if !errors.Is(v.Read(ctx, c.Span{Length: 4096}, func(content.Piece) error { return stop }), stop) {
				t.Fatal("emitter")
			}
		}
	}
}
func TestDisagreementAtExactBytes(t *testing.T) {
	slots := make([]slot, 3)
	for i := range slots {
		data := []byte("abcdefghij")
		if i == 2 {
			data[3] = 'x'
			data[4] = 'y'
			data[9] = 'z'
		}
		d := c.ViewDescriptor{ID: "abc"[i : i+1], Read: c.Span{Length: 10}}
		v, err := content.NewSource(bytes.NewReader(data), d.ID, d, nil, 2, 0)
		if err != nil {
			t.Fatal(err)
		}
		slots[i] = slot{input: v, disk: &c.MDRecord{Data: d.Read}}
	}
	a := array{slots: slots, desc: c.ViewDescriptor{ID: "r", Read: c.Span{Length: 10}}, layout: c.MDArray{Level: 1}}
	var out []c.Extent
	err := a.Read(context.Background(), a.desc.Read, func(p content.Piece) error { out = content.AppendExtent(out, p.Extent); return nil })
	if err != nil || len(out) != 4 || out[1].State != c.Missing || out[1].Length != 2 || out[3].Offset != 9 || len(out[3].Derivation.Inputs) != 3 {
		t.Fatal(err, out)
	}
}
