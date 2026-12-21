package fsdriver_test

import (
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"math"
	"testing"
)

func TestNoGuessedLength(t *testing.T) {
	key := f.Key{Volume: "v", Object: "7"}
	data := f.Run{Span: f.Span{Offset: 100, Length: 3}, State: f.Data, Physical: 13, Member: "data"}
	for _, x := range [][]f.Run{nil, {data, data}, {{Span: data.Span, State: f.Zero}}, {{Span: data.Span, State: f.Inferred}}, {{Span: data.Span, State: f.Missing}}, {{Span: data.Span, State: f.Data, Physical: math.MaxInt64, Member: "m"}}, {{Span: f.Span{Offset: math.MaxInt64, Length: 1}, State: f.Data, Member: "d"}}} {
		if _, e := f.FragmentObject(key, x, "unbound"); e == nil {
			t.Fatal(x)
		}
	}
	o, e := f.FragmentObject(key, []f.Run{data}, "unbound")
	if e != nil || o.Size != 3 || o.Fragment.Offset != 100 || o.Runs[0].Offset != 0 {
		t.Fatal(o, e)
	}
	for _, bad := range []func(*f.Object){
		func(x *f.Object) { x.Status = f.Live }, func(x *f.Object) { x.Size++ },
		func(x *f.Object) { x.Links = []f.Link{{Path: "false"}} },
		func(x *f.Object) { x.Runs = nil }, func(x *f.Object) { x.Runs[0].Offset++ },
		func(x *f.Object) { x.Runs[0].Unit = &f.Unit{} },
	} {
		a := o
		a.Runs = append([]f.Run(nil), o.Runs...)
		bad(&a)
		if f.ValidateFragment(a) == nil {
			t.Fatal(a)
		}
	}
}
