package ext4

import (
	u "github.com/zorrozou/dre/pkg/usage"
	"testing"
)

func TestFreeScanMethodScope(t *testing.T) {
	d := Driver{}
	if _, ok := u.ForFreeScan(d, 0); !ok {
		t.Fatal("default")
	}
	for _, name := range d.Methods() {
		selected, e := d.SelectMethods([]string{name})
		if e != nil {
			t.Fatal(name, e)
		}
		for _, n := range []int{0, 1} {
			if _, ok := u.ForFreeScan(selected, n); ok {
				t.Fatal("method eligible", name, n)
			}
		}
	}
}
