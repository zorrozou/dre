package main

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/zorrozou/dre/pkg/dre"
)

func TestWorkbookTerm(t *testing.T) {
	max := strings.Repeat("月", 341) + "x"
	for input, want := range map[string]string{"x": "x", " a \n": " a ", "字\r\n": "字", max + "\r\n": max} {
		got, e := workbookTerm(iotest.OneByteReader(strings.NewReader(input)))
		if e != nil || got != want {
			t.Fatal("literal line")
		}
	}
	for _, bad := range []io.Reader{nil, bytes.NewReader(nil), strings.NewReader("a\n\n"), strings.NewReader("\n"), strings.NewReader("a\rb"), strings.NewReader("abc\r"), strings.NewReader("a\x00b"), strings.NewReader("\xff"), strings.NewReader(max + "w"), iotest.ErrReader(io.ErrClosedPipe)} {
		if got, e := workbookTerm(bad); e == nil || got != "" {
			t.Fatal("invalid input")
		}
	}
	in := strings.NewReader(strings.Repeat("t", 16384))
	if _, e := workbookTerm(in); e == nil || in.Len() != 16384-dre.MaxWorkbookText-3 {
		t.Fatal("read bound")
	}
	fmt.Println("RU04c input", 4, 11, dre.MaxWorkbookText)
}
