package ext4

import (
	"bytes"
	"encoding/json"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"math"
	"testing"
)

// A 128-byte slot has no extra size word. Unused high words are not
// part of the count or the attribute pointer without their volume flags.
func TestInodeDetailWidth(t *testing.T) {
	d := disk{}
	d.block = 65536
	b := make([]byte, 128)
	le.PutUint16(b[116:], math.MaxUint16)
	le.PutUint16(b[118:], math.MaxUint16)
	le.PutUint32(b[104:], math.MaxUint32)
	le.PutUint32(b[28:], math.MaxUint32)
	le.PutUint32(b[8:], math.MaxUint32)
	base := &f.InodeFields{ATimeLow: math.MaxUint32, BlocksLow: math.MaxUint32}
	small := d.details(b, base).Linux
	if small.ATime.State != "seconds" || small.ATime.Seconds != -1 || small.Created != nil || small.VersionHigh != nil || small.Checksum != nil || small.AttributeBlock != math.MaxUint32 || small.Usage.Count != math.MaxUint32 || small.Usage.Bytes != uint64(math.MaxUint32)*512 {
		t.Fatal("unavailable extra fields were interpreted")
	}
	d.hugeEnabled = true
	d.wideAddress = true
	base.Flags = 0x40000
	full := d.details(b, base).Linux
	if full.Usage.Count != (1<<48)-1 || full.AttributeBlock != (1<<48)-1 || full.Usage.Bytes != math.MaxUint64-65535 {
		t.Fatal("wide values truncated")
	}
	payload, err := json.Marshal(full.Usage)
	if err != nil || !bytes.Contains(payload, []byte(`"bytes":"18446744073709486080"`)) {
		t.Fatal(string(payload), err)
	}
}

func FuzzInodeStamp(fz *testing.F) {
	fz.Add(uint32(0x80000000), uint32(0xfffffffe))
	fz.Add(uint32(0x7fffffff), uint32(3999999999))
	fz.Fuzz(func(t *testing.T, lo, high uint32) {
		var b [8]byte
		le.PutUint32(b[:4], lo)
		le.PutUint32(b[4:], high)
		v := inodeTime(b[:], 0, 4)
		if v.Extra == nil || *v.Extra != high || v.Low != lo || v.Seconds != int64(int32(lo))+int64(high%4)*4294967296 {
			t.Fatal("word round trip")
		}
		if high/4 >= 1000000000 {
			if v.State != "invalid_fraction" || v.Nanoseconds != nil {
				t.Fatal("fraction outside range")
			}
		} else if v.State != "nanoseconds" || v.Nanoseconds == nil || *v.Nanoseconds != high/4 {
			t.Fatal("valid fraction lost")
		}
	})
}
