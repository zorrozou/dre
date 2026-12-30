package ext4

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"reflect"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func detachedInput(size int, checked bool) ([]byte, []byte) {
	b := make([]byte, 1024)
	r := make([]byte, size)
	le := binary.LittleEndian
	le.PutUint32(b, 128)
	le.PutUint32(b[4:], 4096)
	le.PutUint32(b[24:], 2)
	le.PutUint32(b[32:], 4096)
	le.PutUint32(b[40:], 128)
	le.PutUint16(b[56:], 0xef53)
	le.PutUint32(b[76:], 1)
	le.PutUint32(b[84:], 11)
	le.PutUint16(b[88:], uint16(size))
	copy(b[104:], []byte("ext4-record-test"))
	le.PutUint16(r, modeFile|0640)
	le.PutUint16(r[26:], 1)
	le.PutUint32(r[4:], 1000)
	le.PutUint32(r[40:], 1025)
	le.PutUint32(r[100:], 99)
	if size >= 132 {
		le.PutUint16(r[128:], 4)
	}
	if checked {
		le.PutUint32(b[100:], 0x400)
		b[0x175] = 1
		le.PutUint32(b[1020:], rawCRC(math.MaxUint32, b[:1020]))
		sum := rawCRC(numbered(numbered(rawCRC(math.MaxUint32, b[104:120]), 27), 99), r)
		le.PutUint16(r[124:], uint16(sum))
		if size >= 132 {
			le.PutUint16(r[130:], uint16(sum>>16))
		}
	}
	return b, r
}

func TestDetachedRecordChecks(t *testing.T) {
	opts := RecordOptions{Number: 27, IncludeLive: true, Map: true, Details: true}
	for _, size := range []int{128, 256, 512, 1024, 2048, 4096} {
		b, r := detachedInput(size, true)
		before, source := bytes.Clone(b), bytes.Clone(r)
		report, e := DecodeRecord(b, r, opts)
		bits := 32
		if size == 128 {
			bits = 16
		}
		if e != nil || report.CheckBits != bits || report.Location != "unverified" || report.Allocation != "unknown" ||
			report.RecordCheck != "passed" || report.Fields.Details == nil || report.Fields.Map.State != "pointers" ||
			report.Fields.Map.Pointers[0].Physical != 1025 || report.Fields.Map.Pointers[0].State != "declared" {
			t.Fatal(size, e, report)
		}
		if !bytes.Equal(before, b) || !bytes.Equal(source, r) {
			t.Fatal("input modified")
		}
		for _, at := range []int{0, 4, 40, 100, 124, size - 1} {
			r[at] ^= 1
			other := opts
			other.AllowUnchecked = true
			if x, err := DecodeRecord(b, r, other); err == nil || !reflect.DeepEqual(x, DetachedRecord{}) {
				t.Fatal(size, at, err)
			}
			r[at] ^= 1
		}
		clear(r)
		if report.Fields.Map.Pointers[0].Physical != 1025 {
			t.Fatal("aliased")
		}
	}
	b, r := detachedInput(128, false)
	if _, e := DecodeRecord(b, r, opts); !errors.Is(e, c.ErrGrant) {
		t.Fatal(e)
	}
	opts.AllowUnchecked = true
	binary.LittleEndian.PutUint32(r[44:], 1025)
	out, e := DecodeRecord(b, r, opts)
	if e != nil || out.RecordCheck != "not_stored" || out.CheckBits != 0 || out.Fields.Map.State != "conflict" {
		t.Fatal(e, out)
	}
	opts.IncludeLive = false
	if _, e := DecodeRecord(b, r, opts); !errors.Is(e, c.ErrGrant) {
		t.Fatal(e)
	}
}

func FuzzDetachedRecord(f *testing.F) {
	for _, n := range []int{128, 256, 4096} {
		b, r := detachedInput(n, false)
		f.Add(b, r, uint32(27))
	}
	f.Fuzz(func(t *testing.T, b, r []byte, number uint32) {
		x, e := DecodeRecord(b, r, RecordOptions{Number: uint64(number), IncludeLive: true, AllowUnchecked: true, Details: true, Map: true})
		if e != nil {
			if x.Fields != nil || x.Number != 0 || x.RecordSHA256 != "" {
				t.Fatal("partial result on error")
			}
			return
		}
		if len(b) != 1024 || x.InodeSize != int64(len(r)) || x.Number != uint64(number) || x.Fields == nil || x.Fields.Size < 0 ||
			x.Fields.Details == nil || x.Fields.Map == nil || x.Location != "unverified" || x.Allocation != "unknown" || len(x.RecordSHA256) != 64 {
			t.Fatal("invalid detached result")
		}
	})
}
