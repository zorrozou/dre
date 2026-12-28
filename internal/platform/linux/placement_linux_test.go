package linux

import (
	"fmt"
	"testing"
)

func TestStorageDependencies(t *testing.T) {
	nodes := map[string]component{
		"p1": {"diskA", "9", nil}, "p2": {"diskA", "9", nil},
		"p3": {"diskB", "8", nil}, "p4": {"diskC", "4", nil},
		"md":   {"md", "7", []string{"p3", "p2"}},
		"dm":   {"dm", "6", []string{"md", "p3"}},
		"safe": {"target", "5", []string{"p3", "p4"}},
		"x":    {"x", "1", []string{"y"}}, "y": {"y", "2", []string{"x"}},
		"bad": {},
	}
	get := func(id string) (component, error) {
		a, ok := nodes[id]
		if !ok {
			return component{}, fmt.Errorf("absent")
		}
		return a, nil
	}
	walk := func(id string) map[string]component {
		t.Helper()
		w := newTraversal(get)
		if e := w.walk(id); e != nil {
			t.Fatal(e)
		}
		return w.seen
	}
	read := walk("p1")
	for _, id := range []string{"p1", "p2", "md", "dm"} {
		if _, e := isolation(read, walk(id)); e == nil {
			t.Fatal("shared device", id)
		}
	}
	for _, id := range []string{"x", "missing", "bad"} {
		if newTraversal(get).walk(id) == nil {
			t.Fatal("unknown root", id)
		}
	}
	first, e := isolation(read, walk("safe"))
	if e != nil || len(first) != 64 {
		t.Fatal(e)
	}
	nodes["safe"] = component{"target", "5", []string{"p4", "p3"}}
	if next, e := isolation(read, walk("safe")); e != nil || next != first {
		t.Fatal("dependency order")
	}
	nodes["p3"] = component{"diskB", "99", nil}
	if next, e := isolation(read, walk("safe")); e != nil || next == first {
		t.Fatal("missed replacement")
	}
	for i := 0; i <= maxStorageNodes; i++ {
		id := fmt.Sprint(i)
		nodes[id] = component{id, "1", []string{fmt.Sprint(i + 1)}}
	}
	if newTraversal(get).walk("0") == nil {
		t.Fatal("fanout limit")
	}
	for _, id := range []string{"", "1", "8:0/x", "8:00", "8:-1", "../8:1", "0:0:0", "7:4294967296"} {
		if validDev(id) {
			t.Fatal(id)
		}
	}
}
