package catalog

import (
	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/names"
	"testing"
)

func TestSubstitutionsAreNeverGrants(t *testing.T) {
	var base names.Path
	raw, _ := base.Child("d\xff")
	trueDir, _ := base.Child(raw.String())
	a, _ := raw.Child("file")
	b, _ := trueDir.Child("file")
	l := f.Link{Proven: true, Visibility: f.Visible, Reason: "parent confirmed"}
	hint, linked := f.Named(l, a), f.Named(l, b)
	if hint.Path != linked.Path || hint.Proven || !linked.Proven {
		t.Fatal(hint, linked)
	}
	q := c.Request{IncludeLive: true, Directory: raw.String()}
	o := c.Object{Status: f.Live, Key: f.Key{Object: "12", Volume: "v"}, Links: []f.Link{hint}}
	p := c.Probe{VolumeID: "v"}
	if validateObject(o, p) != nil || Allowed(q, o) || !Allowed(c.Request{IncludeLive: true}, o) {
		t.Fatal("scope")
	}
	o.Links[0].Proven = true
	if validateObject(o, p) == nil || Allowed(q, o) {
		t.Fatal("upgraded")
	}
	o.Links[0] = hint
	o.Links[0].Original.Hex += "00"
	if validateObject(o, p) == nil {
		t.Fatal("tampered")
	}
	o.Links = []f.Link{hint, linked}
	if validateObject(o, p) != nil || !Allowed(q, o) {
		t.Fatal("independent literal alias")
	}
}
