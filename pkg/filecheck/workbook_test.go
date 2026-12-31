package filecheck_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	f "github.com/zorrozou/dre/pkg/filecheck"
	"github.com/zorrozou/dre/pkg/fsdriver"
)

func sheetFixture(t testing.TB, replace func(string) string) []byte {
	t.Helper()
	const ns = "http://schemas.openxmlformats.org/"
	const office = ns + "officeDocument/2006/relationships"
	const rel = ns + "package/2006/relationships"
	const content = ns + "package/2006/content-types"
	const main = ns + "spreadsheetml/2006/main"
	const media = "application/vnd.openxmlformats-officedocument.spreadsheetml."
	const label = "字&amp;B🌧"
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	put := func(name, xml string) {
		w, e := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if e != nil {
			t.Fatal(e)
		}
		if replace != nil {
			xml = replace(xml)
		}
		if _, e = io.WriteString(w, xml); e != nil {
			t.Fatal(e)
		}
	}

	// Deliberately read the last worksheet before the shared strings and
	// the first one. A hidden tab must not alter the public match order.
	types := `<Types xmlns="` + content + `"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>`
	links := `<Relationships xmlns="` + rel + `">`
	declare := func(id, part, role, kind string) {
		types += `<Override PartName="/xl/` + part + `" ContentType="` + media + kind + `+xml"/>`
		links += `<Relationship Id="` + id + `" Type="` + office + `/` + role + `" Target="` + part + `"/>`
	}
	sheet := func(id, cells string) {
		path := "worksheets/" + id + ".xml"
		declare(id, path, "worksheet", "worksheet")
		put("xl/"+path, `<worksheet xmlns="`+main+`"><sheetData><row r="7">`+cells+`</row></sheetData></worksheet>`)
	}
	sheet("last", `<c r="B7" t="s"><v>0</v></c>`)
	sheet("private", `<c r="D7" t="inlineStr"><is><t>not_for_output</t></is></c>`)
	sheet("first", `<c r="B7" t="inlineStr"><is><t>`+label+`</t></is></c><c r="AA7" t="s"><v>0</v></c><c r="AD7" t="str"><f>cached</f><v>`+label+`</v></c><c r="XFD7"><v>901</v></c>`)
	declare("sst", "sharedStrings.xml", "sharedStrings", "sharedStrings")
	put("xl/sharedStrings.xml", `<sst xmlns="`+main+`" count="2" uniqueCount="2"><si><t>`+label+`</t></si><si><t>unused-text</t></si></sst>`)
	put("_rels/.rels", `<Relationships xmlns="`+rel+`"><Relationship Id="book" Type="`+office+`/officeDocument" Target="xl/workbook.xml"/></Relationships>`)
	put("xl/workbook.xml", `<workbook xmlns="`+main+`" xmlns:r="`+office+`"><sheets><sheet name="tab_title" sheetId="15" r:id="first"/><sheet name="hidden_title" sheetId="20" r:id="private" state="veryHidden"/><sheet name="last_title" sheetId="2" r:id="last"/></sheets></workbook>`)
	put("xl/_rels/workbook.xml.rels", links+"</Relationships>")
	types += `<Override PartName="/xl/workbook.xml" ContentType="` + media + `sheet.main+xml"/></Types>`
	put("[Content_Types].xml", types)
	put("docProps/other.xml", "other-content")
	if e := z.Close(); e != nil {
		t.Fatal(e)
	}
	return out.Bytes()
}

func TestWorkbookSearch(t *testing.T) {
	data := sheetFixture(t, nil)
	const term = "字&B🌧"
	want := []f.WorkbookHit{{Sheet: 1, Row: 7, Column: 2}, {Sheet: 1, Row: 7, Column: 27}, {Sheet: 3, Row: 7, Column: 2}}
	for _, q := range []f.WorkbookQuery{{Text: term, Limit: 1}, {Text: "&B", Contains: true, Limit: 2}, {Text: "🌧", Contains: true, Limit: 256}} {
		r, e := f.SearchWorkbook(t.Context(), data, q)
		if e != nil || r.Bytes != int64(len(data)) || r.SHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) || r.Format != "zip-xlsx" ||
			r.Sheets != 3 || r.HiddenSheets != 1 || r.Cells != 6 || r.TextCells != 3 || r.Matches != 3 || r.Truncated != (q.Limit < 3) ||
			!slices.Equal(r.Hits, want[:min(3, q.Limit)]) {
			t.Fatal(e, r)
		}
		b, e := json.Marshal([]any{q, r})
		if e != nil || bytes.Contains(b, []byte("🌧")) || bytes.Contains(b, []byte("title")) || bytes.Contains(b, []byte("cached")) {
			t.Fatal("data in report")
		}
	}
	for _, word := range []string{"cached", "901", "B", "字&b🌧", "tab_title", "not_for_output", "unused-text", "other-content"} {
		r, e := f.SearchWorkbook(t.Context(), data, f.WorkbookQuery{Text: word, Limit: 1})
		if e != nil || r.Matches != 0 || len(r.Hits) != 0 || r.Truncated {
			t.Fatal(e, r)
		}
	}
	var wg sync.WaitGroup
	for k := range 32 {
		wg.Go(func() {
			q := f.WorkbookQuery{Text: term, Limit: k + 1}
			if k%2 == 1 {
				q.Text = "other"
			}
			r, e := f.SearchWorkbook(t.Context(), data, q)
			if e != nil || r.Matches != 3*(1-k%2) {
				t.Error("concurrent result", k, e)
			}
		})
	}
	wg.Wait()
	fmt.Println("RU04a text", 3, 3, 8, 32)
}

func TestWorkbookScope(t *testing.T) {
	raw := sheetFixture(t, nil)
	q := f.WorkbookQuery{Text: "字&B🌧", Limit: 1}
	ctx := t.Context()
	reject := func(ctx context.Context, data []byte, q f.WorkbookQuery, want error) {
		t.Helper()
		r, e := f.SearchWorkbook(ctx, data, q)
		if !errors.Is(e, want) || !reflect.DeepEqual(r, f.WorkbookReport{}) {
			t.Fatal("accepted", len(data), e, r)
		}
	}
	for _, data := range [][]byte{nil, raw[:21], raw[:len(raw)-1], append([]byte{1}, raw...), append(bytes.Clone(raw), 1), bytes.Replace(raw, []byte("other-content"), []byte("other-contenX"), 1)} {
		reject(ctx, data, q, f.ErrWorkbook)
	}
	for _, p := range [][2]string{
		{`count="2"`, `count="1"`}, {`<v>0`, `<v>2`}, {`r:id="first"`, `r:id="last"`},
		{`r="XFD7"`, `r="XFE7"`}, {`name="tab_title"`, `name="last_title"`},
		{`Target="worksheets/private.xml"`, `Target="../other.xml"`}, {`<sheetData>`, `<sheetData/><sheetData>`},
		{`t="inlineStr"`, `t="q"`}, {`</sst>`, `</sst><sst/>`},
	} {
		if !bytes.Contains(raw, []byte(p[0])) {
			t.Fatal("missing fixture")
		}
		b := sheetFixture(t, func(s string) string { return strings.Replace(s, p[0], p[1], 1) })
		reject(ctx, b, q, f.ErrWorkbook)
	}
	stop, cancel := context.WithCancel(ctx)
	cancel()
	reject(stop, raw, q, context.Canceled)
	reject(ctx, raw, f.WorkbookQuery{}, fsdriver.ErrRange)
	reject(ctx, make([]byte, f.MaxWorkbookBytes+1), q, fsdriver.ErrBudget)
	fmt.Println("RU04a boundaries", 6, 9, 3)
}

// The laboratory supplies only synthetic inputs, over a pipe. Avoid
// logging either the input or the keyword on all failure paths.
func TestWorkbookPipe(t *testing.T) {
	if os.Getenv("DRE_REMOTE_LAB") != "1" || os.Getenv("DRE_WORKBOOK_PIPE") != "1" {
		t.Skip("private fixtures only")
	}
	var batch []struct {
		Data     []byte
		Text     string
		Contains bool
		Limit    int
	}
	if e := json.NewDecoder(io.LimitReader(os.Stdin, 128<<20)).Decode(&batch); e != nil || len(batch) == 0 || len(batch) > 256 {
		t.Fatal("invalid batch")
	}
	var out []*f.WorkbookReport
	for i, v := range batch {
		r, e := f.SearchWorkbook(t.Context(), v.Data, f.WorkbookQuery{Text: v.Text, Contains: v.Contains, Limit: v.Limit})
		if e != nil {
			if !errors.Is(e, f.ErrWorkbook) || !reflect.DeepEqual(r, f.WorkbookReport{}) {
				t.Fatal("query", i, e)
			}
			out = append(out, nil)
		} else {
			out = append(out, &r)
		}
	}
	b, e := json.Marshal(out)
	if e != nil {
		t.Fatal("encode")
	}
	fmt.Println(string(b))
}

func FuzzBookLocations(fz *testing.F) {
	fz.Add(sheetFixture(fz, nil), uint8(2))
	fz.Add([]byte("PK\x05\x06"), uint8(0))
	fz.Fuzz(func(t *testing.T, data []byte, n uint8) {
		if len(data) > 8192 {
			return
		}
		limit := int(n) + 1
		r, e := f.SearchWorkbook(t.Context(), data, f.WorkbookQuery{Text: "字", Contains: true, Limit: limit})
		if e != nil {
			if !reflect.DeepEqual(r, f.WorkbookReport{}) {
				t.Fatal("partial report")
			}
			return
		}
		if r.SHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) || r.Cells < r.TextCells || r.TextCells < r.Matches || len(r.Hits) != min(limit, r.Matches) || r.Truncated != (len(r.Hits) < r.Matches) {
			t.Fatal("counts")
		}
		var prev f.WorkbookHit
		for _, h := range r.Hits {
			if h.Sheet < 1 || h.Sheet > r.Sheets || h.Row < 1 || h.Column < 1 || h.Sheet < prev.Sheet || h.Sheet == prev.Sheet && (h.Row < prev.Row || h.Row == prev.Row && h.Column <= prev.Column) {
				t.Fatal("order")
			}
			prev = h
		}
	})
}
