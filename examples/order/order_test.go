package order_test

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	n "github.com/zorrozou/dre/pkg/names"
)

func TestClassic(t *testing.T) {
	path := os.Getenv("DRE_ORDER_CASE")
	if path == "" {
		t.Skip("optional fresh HFS oracle")
	}
	if os.Getenv("DRE_REMOTE_LAB") != "1" || !filepath.IsAbs(path) {
		t.Fatal("designated lab only")
	}
	b, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	var r struct {
		Weights      []uint32
		Raw, Display []string
		All          string
	}
	if e = json.Unmarshal(b, &r); e != nil {
		t.Fatal(e)
	}
	order, ok := n.NewOrder(n.MacRoman, r.Weights)
	if !ok || len(r.Raw) != 27 || len(r.Raw) != len(r.Display) {
		t.Fatal("reference")
	}
	clear(r.Weights)
	var prior string
	for i, item := range r.Raw {
		buf, e := hex.DecodeString(item)
		if e != nil {
			t.Fatal(e)
		}
		raw := string(buf)
		if cmp, known := order.Compare(prior, raw); !known || cmp >= 0 {
			t.Fatal("not in leaf order", i, item, known, cmp)
		}
		prior = raw
		if text, ok := n.Decode(raw, n.MacRomanEuro); !ok || text != r.Display[i] {
			t.Fatal(item, text)
		}
		p, ok := n.Path{}.Append(raw, n.MacRoman)
		if !ok || p.Exact() == (raw == "A/B" || raw == "\xdb") || !p.Original().Matches(p.String()) {
			t.Fatal(raw, p)
		}
	}
	for i, want := range []rune(r.All) {
		if got, ok := n.Decode(string([]byte{byte(i)}), n.MacRomanEuro); !ok || got != string(want) {
			t.Fatal(i, got, want)
		}
	}
	for _, pair := range [][2]string{{"CAF\x83", "Caf\x8e"}, {"caf\x8e", "Caf\x8e"}, {"\xaeTHER", "\xaether"}, {"Z\x86RICH", "Z\x9frich"}} {
		if cmp, valid := order.Compare(pair[0], pair[1]); !valid || cmp != 0 {
			t.Fatal(pair, cmp, valid)
		}
	}
	if cmp, known := order.Compare("StraSSe", "Stra\xa7e"); !known || cmp == 0 {
		t.Fatal("unexpected expansion")
	}
}

func TestOrder(t *testing.T) {
	table := make([]uint32, 65536)
	for i := range table {
		table[i] = uint32(i)
	}
	table['a'] = 'A'
	table['?'] = n.Unmapped
	table['-'] = n.Ignore
	for _, enc := range []n.Encoding{n.Bytes, n.MacRoman, n.Opaque, n.UTF16LE, n.UTF16BE} {
		width := 1
		if enc == n.UTF16BE || enc == n.UTF16LE {
			width = 2
		}
		o, ok := n.NewOrder(enc, table[:1<<(8*width)])
		if !ok {
			t.Fatal(enc)
		}
		bin, ok := n.BinaryOrder(enc)
		if !ok {
			t.Fatal(enc)
		}
		raw := func(text string) string {
			if width == 1 {
				return text
			}
			var buf []byte
			for _, c := range text {
				if enc == n.UTF16BE {
					buf = binary.BigEndian.AppendUint16(buf, uint16(c))
				} else {
					buf = binary.LittleEndian.AppendUint16(buf, uint16(c))
				}
			}
			return string(buf)
		}
		if c, ok := o.Compare(raw("An-"), raw("an")); !ok || c != 0 {
			t.Fatal(c, ok)
		}
		if c, ok := bin.Compare(raw("An-"), raw("an")); !ok || c >= 0 {
			t.Fatal(c, ok)
		}
		if _, ok := o.Compare(raw("a?"), raw("z")); ok {
			t.Fatal("unknown suffix")
		}
		if c, ok := o.Compare(raw("A\x00"), raw("A")); !ok || c <= 0 {
			t.Fatal("zero is a weight")
		}
		if _, ok := o.Key(raw(strings.Repeat("x", 256))); ok {
			t.Fatal("too long")
		}
		if width == 2 {
			if _, ok := o.Key("x"); ok {
				t.Fatal("truncated")
			}
			if c, ok := o.Compare(raw("ÿ"), raw("Ā")); !ok || c >= 0 {
				t.Fatal("byte order")
			}
		}
	}
	if _, ok := (n.Order{}).Key(""); ok {
		t.Fatal("no rules")
	}
	if _, ok := n.NewOrder(n.Bytes, table); ok {
		t.Fatal("size")
	}
	if _, ok := n.NewOrder("other", nil); ok {
		t.Fatal("encoding")
	}
	table[0] = n.Unmapped + 1
	if _, ok := n.NewOrder(n.UTF16LE, table); ok {
		t.Fatal("bad weight")
	}
}

func TestUncertain(t *testing.T) {
	for _, tt := range []struct {
		enc   n.Encoding
		value string
		exact bool
	}{
		{n.MacRoman, "", false}, {n.Opaque, "", false}, {n.MacRomanCurrency, "¤", true}, {n.MacRomanEuro, "€", true},
	} {
		p, ok := n.Path{}.Append("\xdb", tt.enc)
		if !ok || p.Exact() != tt.exact {
			t.Fatal(tt)
		}
		l := f.Named(f.Link{Proven: true, Reason: "exact parent", Visibility: f.Visible}, p)
		if l.Proven != tt.exact || !l.Original.Matches(l.Path) {
			t.Fatal(tt, l)
		}
		if tt.exact {
			if l.Path != tt.value {
				t.Fatal(l)
			}
		} else if l.Original.Hex != "db" || l.Original.Matches(l.Path+"!") {
			t.Fatal(l)
		}
	}
	p, ok := n.Path{}.Append("a/b", n.MacRoman)
	if !ok || p.Exact() || strings.Contains(p.String(), "/") {
		t.Fatal(p)
	}
	for _, bad := range []string{".", "..", "\x00", strings.Repeat("x", 256)} {
		if _, ok := p.Append(bad, n.MacRoman); ok {
			t.Fatal(bad)
		}
	}
	if _, ok := p.Append("next", n.MacRomanEuro); ok {
		t.Fatal("changed domain")
	}
}

func FuzzOrder(fz *testing.F) {
	fz.Add([]byte("Q0"), []byte("q1"))
	fz.Add([]byte("\x80a"), []byte("\xdb"))
	table := make([]uint32, 256)
	for i := range table {
		table[i] = uint32((i * 185) % 130)
	}
	table[0] = n.Ignore
	table[255] = n.Unmapped
	rule, _ := n.NewOrder(n.MacRoman, table)
	expected := func(b []byte) ([]uint32, bool) {
		if len(b) > 255 || slices.Contains(b, byte(255)) {
			return nil, false
		}
		var x []uint32
		for _, c := range b {
			if c != 0 {
				x = append(x, table[c])
			}
		}
		return x, true
	}
	fz.Fuzz(func(t *testing.T, a, b []byte) {
		if len(a)+len(b) > 2048 {
			return
		}
		x, xa := expected(a)
		y, yb := expected(b)
		got, ok := rule.Compare(string(a), string(b))
		if ok != (xa && yb) || ok && got != slices.Compare(x, y) {
			t.Fatal(got, ok, x, y)
		}
		for _, enc := range []n.Encoding{n.MacRoman, n.MacRomanCurrency, n.MacRomanEuro, n.Opaque} {
			p, valid := n.Path{}.Append(string(a), enc)
			if !valid {
				continue
			}
			if !p.Original().Matches(p.String()) || strings.ContainsAny(p.String(), "/:\\\x00") {
				t.Fatal(p)
			}
			if !p.Exact() && p.Original().Hex != hex.EncodeToString(a) {
				t.Fatal(p)
			}
		}
	})
}
