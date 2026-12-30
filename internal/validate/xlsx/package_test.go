package xlsx

import (
	"bytes"
	"context"
	"encoding/xml"
	"strings"
	"testing"
)

func TestAddress(t *testing.T) {
	for raw, want := range map[string]cell{"A1": {1, 1}, "Z2": {2, 26}, "AA19": {19, 27}, "XFD1048576": {maxRow, maxCol}} {
		if c, ok := address(raw); !ok || c != want {
			t.Fatal(raw, c, ok)
		}
	}
	for _, s := range []string{"", "1", "a1", "$A1", "A0", "A01", "A1 ", "A-1", "XFE1", "B1048577", "AAAA2", "AA+2", "R1C1", "X1X", "A12345678901"} {
		if _, ok := address(s); ok {
			t.Fatal(s)
		}
	}
	for _, name := range []string{"", "x/", "/x", ".", "..", "x./y", "x/../y", "xl//a", "a://b", "x%25", "x\\a", "a\x00", strings.Repeat("w", 256)} {
		if canonical(name) {
			t.Fatal(name)
		}
	}
}

func TestXMLBounds(t *testing.T) {
	initial := "<sheet xmlns=\"test\""
	parse := func(ctx context.Context, b string) bool {
		return walk(ctx, []byte(b), "test", "sheet", func([]string, xml.Token) bool { return true })
	}
	good := initial + " a=\"1>2\"><v>word&amp;value</v></sheet>"
	if !parse(t.Context(), good) {
		t.Fatal("simple XML")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if parse(ctx, good) {
		t.Fatal("canceled")
	}
	for _, b := range []string{
		"", good + good, good + "x", "x" + good, "<?request test?>" + good, "<!DOCTYPE sheet>" + good,
		initial + " a='1' a='2'/>", initial + "><child xmlns='other'/></sheet>",
		initial + "><unknown>&bad;</unknown></sheet>", initial + "><x></sheet>",
		initial + ">" + strings.Repeat("<v>", 64) + strings.Repeat("</v>", 64) + "</sheet>",
		initial + " a='>' b='" + strings.Repeat("w", 4100) + "'/>", initial + strings.Repeat(" a='b'", 65) + "/>",
	} {
		if parse(t.Context(), b) {
			t.Fatal("unexpected XML", len(b))
		}
	}
}

func TestPartBudgets(t *testing.T) {
	if New(4) != nil || New(maxNames+1) != nil {
		t.Fatal("name cap")
	}
	var z *Probe
	z.Register(0, nil, 1)
	if z.Ready() || z.Want(0) {
		t.Fatal("nil probe")
	}
	if _, ok := z.Final(); ok {
		t.Fatal("empty")
	}
	for _, items := range [][]string{{book, book}, {book, "XL/Workbook.xml"}, {"xl/vbaProject.bin"}, {"http://invalid"}, {"xl/../a"}} {
		p := New(5)
		for i, name := range items {
			p.Register(int64(i), []byte(name), 1)
		}
		if !p.bad {
			t.Fatal(items)
		}
	}
	for _, n := range []uint64{0, maxPart + 1, ^uint64(0)} {
		p := New(5)
		p.Register(0, []byte(book), n)
		if !p.bad {
			t.Fatal(n)
		}
	}
	for _, size := range []uint64{32, maxPart} {
		p := New(5)
		for i, name := range []string{types, root, book, links, worksheets + "sheet1.xml"} {
			p.Register(int64(i), []byte(name), size)
		}
		if p.Ready() != (size == 32) {
			t.Fatal(size)
		}
		if size != 32 {
			continue
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if e := p.Observe(ctx, 0, bytes.Repeat([]byte("a"), int(size))); e != context.Canceled {
			t.Fatal(e)
		}
	}
}

func TestRows(t *testing.T) {
	const head = "<worksheet xmlns=\"" + sheetNS + "\"><dimension ref=\"A1:D2\"/><sheetData><row r=\"2\">"
	const tail = "</row></sheetData></worksheet>"
	good := "<c r=\"A2\"><f>1+1</f><v>2</v></c><c r=\"B2\" t=\"b\"><v>1</v></c>" +
		"<c r=\"C2\" t=\"inlineStr\"><is><t>text</t></is></c><c r=\"D2\" t=\"s\"><v>3</v></c>"
	p := New(5)
	if !p.worksheet(t.Context(), []byte(head+good+tail)) || p.stats.Cells != 4 || p.stats.References != 1 || p.highest != 3 {
		t.Fatal(p)
	}
	for _, bad := range []string{
		"<c r='A1'/>", "<c r='E2'/>", "<c r='C2'/><c r='B2'/>", "<c r='C2'/><c r='C2'/>",
		"<c r='B2' t='b'><v>3</v></c>", "<c r='B2'><v>Inf</v></c>", "<c r='B2'><v>NaN</v></c>",
		"<c r='A2'><v>1</v><v>2</v></c>", "<c r='A2' t='s'><v>01</v></c>", "<c r='A2' t='s'/>",
		"<c r='A2' t='inlineStr'><v>2</v></c>", "<c r='A2' t='inlineStr'><is/></c>",
	} {
		if New(5).worksheet(t.Context(), []byte(head+bad+tail)) {
			t.Fatal(bad)
		}
	}
}

func FuzzSpreadsheet(f *testing.F) {
	const valid = "<worksheet xmlns=\"" + sheetNS + "\"><sheetData><row r=\"1\"><c r=\"A1\"><v>22.4</v></c></row></sheetData></worksheet>"
	f.Add(uint16(0), []byte("<"))
	f.Add(uint16(14), []byte("xmlns"))
	f.Add(uint16(111), []byte("\xff"))
	f.Fuzz(func(t *testing.T, at uint16, diff []byte) {
		data := []byte(valid)
		copy(data[int(at)%len(data):], diff)
		p := New(5)
		p.worksheet(t.Context(), data)
		if p.stats.Cells < 0 || p.stats.References > p.stats.Cells {
			t.Fatal(p.stats)
		}
		p.workbook(t.Context(), data)
		p.texts(t.Context(), data)
		p.relationships(t.Context(), data, true)
		p.contentTypes(t.Context(), data)
		if _, ok := p.Final(); ok {
			t.Fatal("partial package")
		}
	})
}
