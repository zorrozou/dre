package names

import (
	"encoding/binary"
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"
)

func TestStrict(t *testing.T) {
	var root Path
	for _, enc := range []Encoding{Bytes, UTF16LE, UTF16BE} {
		for _, raw := range []string{"", strings.Repeat("x", 511)} {
			if _, ok := root.Append(raw, enc); ok {
				t.Fatal(enc, len(raw))
			}
		}
	}
	for _, raw := range []string{".", "..", "a/b", "a\x00b", "\xff/\x00", strings.Repeat("a", 256)} {
		if _, ok := root.Child(raw); ok {
			t.Fatal(raw)
		}
	}
	if _, ok := root.Append("ok", "unknown"); ok {
		t.Fatal("unknown")
	}
	for _, in := range [][]uint16{{0xd800}, {0xdc00}, {0xd800, 65}, {0xdc00, 0xd800}, {1, 0xdbff, 0xdbff, 0xdfff}, make([]uint16, 256)} {
		if _, ok := UTF16(in); ok {
			t.Fatal(in)
		}
	}
	if s, ok := UTF16([]uint16{0xfffd, 0xd83d, 0xdcbe}); !ok || s != "�💾" {
		t.Fatal(s, ok)
	}
	for _, raw := range []string{"\xff\xfe/", "\x00\x00", "\x00\xd8/\x00", ".\x00.\x00", "\xff\xdc\x00\x00"} {
		if _, ok := root.Append(raw, UTF16LE); ok {
			t.Fatal(raw)
		}
	}
	for _, tt := range []struct {
		raw string
		enc Encoding
	}{
		{"\x00\xd8", UTF16LE}, {"\xd8\x00", UTF16BE}, {"\xff", Bytes}, {"x:y", Bytes},
	} {
		p, ok := root.Append(tt.raw, tt.enc)
		if !ok || p.Exact() || !p.Original().Matches(p.String()) || p.Original().Matches("different") {
			t.Fatal(tt, p)
		}
		if _, ok = p.Append("x\x00", map[bool]Encoding{true: UTF16LE, false: Bytes}[tt.enc == Bytes]); ok {
			t.Fatal("mixed")
		}
	}
	if _, ok := Decode("a", UTF16BE); ok {
		t.Fatal("odd")
	}
	for _, in := range []Original{{Bytes, "FF"}, {Bytes, "ff/"}, {Bytes, "/ff"}, {Bytes, "0"}, {Bytes, "5a"}, {Bytes, "66"}, {UTF16BE, "ff"}, {UTF16LE, "d800"}, {"", "ff"}, {Bytes, strings.Repeat("fe", 256)}} {
		p, _ := root.Child("\xff")
		if in.Matches(p.String()) || in.Matches("f") {
			t.Fatal(in)
		}
	}
	p, _ := root.Child(strings.Repeat("x", 255))
	for i := 1; i < 16; i++ {
		var ok bool
		p, ok = p.Child(strings.Repeat("x", 255))
		if !ok {
			t.Fatal("early")
		}
	}
	if len(p.String()) != 4095 {
		t.Fatal(p)
	}
	if _, ok := p.Child("a"); ok {
		t.Fatal("long")
	}
}

func FuzzNames(fz *testing.F) {
	for _, s := range []string{"abc", "file\xff", "x\x00\xfd\xff", "\xff\xfd", "\xd8\x00", "\xe9\x00", "💾", "a:b", "a\nb", "raw/\xff"} {
		fz.Add(s)
	}
	fz.Fuzz(func(t *testing.T, s string) {
		if len(s) > 600 {
			return
		}
		for _, enc := range []Encoding{Bytes, UTF16LE, UTF16BE} {
			p, ok := (Path{}).Append(s, enc)
			if !ok {
				continue
			}
			if p.String() == "" || !utf8.ValidString(p.String()) || strings.ContainsAny(p.String(), "\x00\\:/") || !p.Original().Matches(p.String()) {
				t.Fatal("unsafe", enc, p)
			}
			if p.Exact() {
				recovered := p.String()
				if enc != Bytes {
					words := utf16.Encode([]rune(recovered))
					b := make([]byte, len(words)*2)
					for i, w := range words {
						if enc == UTF16BE {
							binary.BigEndian.PutUint16(b[2*i:], w)
						} else {
							binary.LittleEndian.PutUint16(b[2*i:], w)
						}
					}
					recovered = string(b)
				}
				if recovered != s {
					t.Fatal("lossy", enc, p)
				}
			} else if p.Original().Matches(p.String() + "x") {
				t.Fatal("changed label")
			}
			q, ok := p.Append(s, enc)
			if !ok || q.Exact() != p.Exact() || !q.Original().Matches(q.String()) {
				t.Fatal("joining", enc, q)
			}
			_ = (Original{enc, s}).Matches(q.String())
		}
	})
}
