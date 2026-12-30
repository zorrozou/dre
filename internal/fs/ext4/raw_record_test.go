package ext4

import (
	"bytes"
	"encoding/binary"
	"errors"
	"reflect"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func TestRawRecord(t *testing.T) {
	_, seed := detachedInput(256, true)
	opts := RawOptions{Details: true, Map: true}
	if _, e := DecodeRawLinuxRecord(seed, opts); !errors.Is(e, c.ErrGrant) {
		t.Fatal(e)
	}
	opts.IncludeLive = true
	for n := 128; n <= 65536; n *= 2 {
		b := make([]byte, n)
		copy(b, seed)
		saved := bytes.Clone(b)
		v, e := DecodeRawLinuxRecord(b, opts)
		if e != nil || v.Mapping.State != "unknown_layout" || v.RecordCheck != "unverified" || v.Details == nil || v.Length != n {
			t.Fatal(e, v)
		}
		if v.Fields.Map != nil || v.Fields.Details != nil || !bytes.Equal(saved, b) {
			t.Fatal("input or output")
		}
		opt := opts
		opt.AssumeClassic = true
		fields, err := DecodeRawLinuxRecord(b, opt)
		if err != nil || len(fields.Mapping.ClassicWords) != 15 || fields.Mapping.ClassicWords[0] != 1025 {
			t.Fatal(err, fields)
		}
		clear(b)
		if fields.Mapping.ClassicWords[0] != 1025 || fields.Fields.Size != 1000 {
			t.Fatal("retained sample")
		}
	}
	b := bytes.Clone(seed)
	le := binary.LittleEndian
	le.PutUint32(b[32:], extentFlag)
	le.PutUint16(b[40:], 0xf30a)
	le.PutUint16(b[42:], 1)
	le.PutUint16(b[44:], 4)
	le.PutUint16(b[46:], 3)
	le.PutUint32(b[56:], 0xffffffff)
	le.PutUint16(b[60:], 0xeeee)
	x, e := DecodeRawLinuxRecord(b, opts)
	if e != nil || x.Mapping.State != "unverified_root" || len(x.Mapping.Slots) != 4 || x.Mapping.Slots[0].Physical != 0xeeeeffffffff ||
		x.Mapping.Slots[0].State != "in_count" || x.Mapping.Slots[1].State != "outside_count" {
		t.Fatal(e, x)
	}
	le.PutUint16(b[42:], 5)
	x, e = DecodeRawLinuxRecord(b, opts)
	if e != nil || x.Mapping.State != "invalid_header" || x.Mapping.Header != nil || x.Mapping.Slots != nil {
		t.Fatal(e, x)
	}
}

func FuzzRawLinuxRecord(f *testing.F) {
	_, b := detachedInput(256, false)
	f.Add(b, true)
	f.Add(b, false)
	f.Fuzz(func(t *testing.T, data []byte, classic bool) {
		opts := RawOptions{Map: true, Details: true, IncludeLive: true, AssumeClassic: classic}
		v, e := DecodeRawLinuxRecord(data, opts)
		if e != nil {
			if !reflect.DeepEqual(v, RawRecord{}) {
				t.Fatal("partial return")
			}
			return
		}
		if v.Length != len(data) || v.Fields == nil || v.Fields.Map != nil || v.Fields.Details != nil || v.Details == nil || v.Mapping == nil ||
			v.Layout != "assumed_linux" || v.Allocation != "unknown" || v.RecordCheck != "unverified" || v.Location != "unverified" {
			t.Fatal("unsupported assertion")
		}
		if (len(v.Mapping.ClassicWords) == 15) != classic {
			t.Fatal("classic assumption")
		}
		if len(v.Mapping.Slots) != 0 && (len(v.Mapping.Slots) != 4 || v.Mapping.Header == nil) {
			t.Fatal("root shape")
		}
	})
}
