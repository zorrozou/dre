package dre

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"math/big"
	"reflect"
	"testing"
)

func TestExt4WindowIsolatesOneRecord(t *testing.T) {
	// A window spanning two record slots is not permission to infer
	// neighbouring file identities. Return only the selected record.
	data := make([]byte, 512)
	for i := 0; i < 2; i++ {
		b := data[i*256:]
		binary.LittleEndian.PutUint16(b, 0x81a4)
		binary.LittleEndian.PutUint32(b[4:], uint32(100+i))
	}
	saved := bytes.Clone(data)
	group := int64(2)
	table := &Ext4InodeTable{Number: 18, BlockSize: 4096, FirstBlock: 5, InodesPerGroup: 8, Group: &group}
	w := Ext4RecordWindow{Start: 5 * 4096, InodeSize: 256, Table: table}
	opts := RawExt4RecordOptions{IncludeLive: true}
	got, e := DecodeExt4Window(data, w, opts)
	if e != nil || got.Record.Fields.Size != 101 || got.Position.Relative != 256 || got.Geometry != "unverified" {
		t.Fatal(got, e)
	}
	if !bytes.Equal(data, saved) {
		t.Fatal("source changed")
	}
	group = 3
	if _, e = DecodeExt4Window(data, w, opts); !errors.Is(e, ErrRange) {
		t.Fatal(e)
	}
	group = 2
	table.Number = 17
	other, e := DecodeExt4Window(data, w, opts)
	if e != nil || other.Record.Fields.Size != 100 || other.Position.Relative != 0 || other.WindowSHA256 != got.WindowSHA256 ||
		other.Record.RecordSHA256 == got.Record.RecordSHA256 {
		t.Fatal(other, e)
	}
	clear(data)
	group = 3
	if got.Position.Table.Number != 18 || *got.Position.Table.Group != 2 || got.Record.Fields.Size != 101 {
		t.Fatal("mutable report")
	}
	if _, e = DecodeExt4Window(data, w, RawExt4RecordOptions{}); !errors.Is(e, ErrGrant) {
		t.Fatal(e)
	}
}

func TestExt4WindowLastByte(t *testing.T) {
	p := int64(math.MaxInt64 - 128)
	w := Ext4RecordWindow{Start: p, InodeSize: 128, ByteOffset: &p}
	if _, e := w.Position(); e != nil {
		t.Fatal(e)
	}
	p++
	if _, e := w.Position(); !errors.Is(e, ErrRange) {
		t.Fatal(e)
	}
	table := &Ext4InodeTable{Number: math.MaxUint32, BlockSize: 65536, FirstBlock: math.MaxInt64, InodesPerGroup: 524288}
	w.Table, w.ByteOffset = table, nil
	if _, e := w.Position(); !errors.Is(e, ErrRange) {
		t.Fatal(e)
	}
}

// Every successful table calculation must agree with independent
// arbitrary-precision arithmetic, including near MaxInt64.
func FuzzExt4RecordWindow(f *testing.F) {
	f.Add(int64(1024), int64(1), uint32(2), uint8(0), uint8(0), uint32(8), false)
	f.Add(int64(0), int64(0), uint32(1), uint8(0), uint8(0), uint32(32), true)
	f.Add(int64(0), int64(math.MaxInt64), uint32(math.MaxUint32), uint8(6), uint8(9), uint32(524288), false)
	f.Fuzz(func(t *testing.T, start, offset int64, id uint32, exp, width uint8, per uint32, absolute bool) {
		size := int64(128) << (width % 10)
		block := int64(1024) << (exp % 7)
		w := Ext4RecordWindow{Start: start, InodeSize: size}
		if absolute {
			w.ByteOffset = &offset
		} else {
			w.Table = &Ext4InodeTable{Number: uint64(id), FirstBlock: offset, BlockSize: block, InodesPerGroup: int64(per)}
		}
		got, e := w.Position()
		if e != nil {
			if !reflect.DeepEqual(got, Ext4RecordPosition{}) {
				t.Fatal("partial result")
			}
			return
		}
		exact := big.NewInt(offset)
		if !absolute {
			if per == 0 || id == 0 || offset <= 0 || block < size || per%8 != 0 || int64(per) > block*8 {
				t.Fatal("invalid table")
			}
			idx := int64((id - 1) % per)
			exact.Mul(exact, big.NewInt(block))
			exact.Add(exact, big.NewInt(idx*size))
			if *got.Index != idx || *got.Group != int64((id-1)/per) {
				t.Fatal("wrong slot")
			}
		}
		if !exact.IsInt64() || exact.Int64() != got.ByteOffset || start < 0 || got.Relative < 0 || got.Relative != got.ByteOffset-start ||
			got.Relative+size > MaxExt4RecordWindow || got.ByteOffset > math.MaxInt64-size {
			t.Fatal(w, got)
		}
	})
}
