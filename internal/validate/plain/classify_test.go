package plain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"testing"
)

func originals(t *testing.T) map[string][2]string {
	t.Helper()
	raw, err := os.ReadFile("testdata/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var table map[string][2]string
	if err := json.Unmarshal(raw, &table); err != nil || len(table) != 33 {
		t.Fatal(len(table), err)
	}
	return table
}

func TestPublicSamples(t *testing.T) {
	table := originals(t)
	kinds := map[string]bool{}
	if len(profiles) != len(table) {
		t.Fatal(len(profiles))
	}
	n := 0
	for i, p := range profiles {
		if p.id != fmt.Sprintf("T%03d", i+1) || p.name == "" || kinds[p.name] {
			t.Fatal(p.id)
		}
		kinds[p.name] = true
		for v, source := range table[p.id] {
			b := []byte(source)
			if len(b) < 24 || len(b) > 439 {
				t.Fatal(p.id, len(b))
			}
			for _, width := range []int{512, 1024, 2048, 4096, 65536} {
				for _, shift := range []int{0, 73, -1} {
					copies := 1
					if shift >= 0 {
						copies = max(1, min(width-shift, width*3910/4096)/len(b))
					}
					used := max(0, shift) + copies*len(b)
					raw := append(bytes.Repeat([]byte(" "), max(0, shift)), bytes.Repeat(b, copies)...)
					raw = append(raw, make([]byte, width-used)...)
					before := bytes.Clone(raw)
					r := Inspect(raw)
					if !bytes.Equal(raw, before) || r.ID != p.id || r.Kind != p.name || r.Score < 70 || r.Score > 100 ||
						r.Signals == 0 || r.Padding != width-used || r.Used != used || r.Split != 0 {
						t.Fatalf("%s example %d width %d shift %d got %+v", p.id, v, width, shift, r)
					}
					n++
				}
			}
		}
	}
	if n != 990 {
		t.Fatal(n)
	}
	t.Log("FC06a", n, "distinct layout tests")
}

func TestFalseAndWeakSignals(t *testing.T) {
	src := originals(t)
	weak := []string{
		"Plain text describing data from an approved sample.\n",
		"本段文字只包含普通中文记录，不属于程序或配置。",
		"In the afternoon, we walked across town.\nIn the evening, we had dinner.\nAt night, the street was quiet.\n",
		"On this day we will return from the field and discuss the results.",
		"There is a reading at the top of the hill. The item count is one.",
		"func x is not proof of a format even if you repeat func x three times.",
		"Double quotes \"\" and braces {} appear in prose as well.",
	}
	for i, s := range weak {
		r := Inspect([]byte(s))
		if r.Kind != "plain" || r.ID != "" || r.Score >= 70 {
			t.Fatal(i, r)
		}
	}
	py := []byte(src["T002"][0])
	for i, row := range [][]byte{
		nil, {}, []byte("hi"), make([]byte, 4096), bytes.Repeat([]byte("y"), 4096),
		bytes.Repeat([]byte("abc123"), 11000), bytes.Join([][]byte{py, py}, []byte{0}),
		bytes.Join([][]byte{py, py}, []byte{0xff}), bytes.Join([][]byte{py, py}, []byte{1}),
		bytes.Join([][]byte{py, py}, []byte{0x80}), bytes.Join([][]byte{py, py}, []byte{27}),
	} {
		if r := Inspect(row); r != (Result{}) {
			t.Fatal(i, r)
		}
	}
	rng := rand.New(rand.NewSource(92461))
	b := make([]byte, 4096)
	for i := 0; i < 2048; i++ {
		_, _ = rng.Read(b)
		if r := Inspect(b); r != (Result{}) {
			t.Fatal(i, r)
		}
	}
	for _, width := range []int{4096, 512, 1024, 65536} {
		b = make([]byte, width)
		for i := 0; i < 512; i++ {
			for j := range b {
				b[j] = byte(32 + rng.Intn(95))
			}
			if r := Inspect(b); r.ID != "" || r.Score >= 70 {
				t.Fatal(width, i, r)
			}
			for j := 79; j < len(b); j += 80 {
				b[j] = 10
			}
			if r := Inspect(b); r.ID != "" || r.Score >= 70 {
				t.Fatal("lines", width, i, r)
			}
		}
	}
}

func TestPartialRunesAndWeights(t *testing.T) {
	samples := originals(t)
	for _, key := range []string{"T002", "T004", "T016", "T018", "T021"} {
		p := []byte(samples[key][0])
		raw := append(append([]byte{0x8e, 0xb0}, p...), 0xe6, 0xb5)
		got := Inspect(raw)
		if got.ID != key || got.Split != 4 || got.Used != len(raw) {
			t.Fatal(key, got)
		}
		once, many := Inspect(p), Inspect(bytes.Repeat(p, 8))
		if once.Score != many.Score || once.Signals != many.Signals {
			t.Fatal(once, many)
		}
	}
}

func FuzzPlain(f *testing.F) {
	f.Add([]byte("Text in three lines\nand two more\nends\n"))
	f.Add([]byte("\xff\x02\x00\x00"))
	f.Add([]byte("one,two,three\n1,2,3\n4,5,6\n"))
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > MaxBlock+1 {
			return
		}
		before := bytes.Clone(b)
		r := Inspect(b)
		if !bytes.Equal(b, before) || r != Inspect(b) || r.Score < 0 || r.Score > 100 {
			t.Fatal(r)
		}
		if r != (Result{}) && (r.Kind == "" || r.Used < 24 || r.Used+r.Padding != len(b) || r.Split < 0 || r.Split > 6) {
			t.Fatal(r)
		}
	})
}
