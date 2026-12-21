package namespace

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func moveFixture(big bool) ([]Node, Layer, map[Reference]f.Object) {
	handle := append([]byte{0, 0xfb, 29, 0, 1}, bytes.Repeat([]byte{17}, 16)...)
	var order binary.AppendByteOrder = binary.LittleEndian
	if big {
		order = binary.BigEndian
		handle[3] = 1
	}
	handle = order.AppendUint32(handle, 23)
	handle = order.AppendUint32(handle, 102)
	src := f.Key{Volume: strings.Repeat("1", 32), Object: "23", Generation: "102"}
	file := f.Key{Volume: src.Volume, Object: "25", Generation: "18"}
	dst := f.Key{Volume: "top", Object: "19"}
	upper := []Node{
		{Path: "previous", Kind: Character},
		{Path: "current", Kind: Directory, Key: dst, Xattrs: map[string][]byte{"trusted.overlay.redirect": []byte("/previous"), "trusted.overlay.origin": handle}},
	}
	low := Layer{ID: "base", Entries: []Entry{{Path: "previous", Kind: Directory, Key: src}, {Path: "previous/report", Kind: File, Key: file}}}
	objects := map[Reference]f.Object{{Layer: "base", Key: file}: {Key: file, Size: 1, Status: f.Live, Runs: []f.Run{{Span: f.Span{Length: 1}, Member: "disk", State: f.Data}}}}
	return upper, low, objects
}

func TestDirectoryRedirectAuthorization(t *testing.T) {
	for _, big := range []bool{false, true} {
		upper, lower, files := moveFixture(big)
		expected, base, original := moveFixture(big)
		ok, issues, e := BindDirectoryMoves(t.Context(), "vol", "top", upper, lower, files)
		if e != nil || len(issues) != 0 || len(ok) != 1 || ok[0].DataLayer != "base" || ok[0].Links[1].Path != "current/report" {
			t.Fatal(e, ok, issues)
		}
		if !reflect.DeepEqual(upper, expected) || !reflect.DeepEqual(lower, base) || !reflect.DeepEqual(files, original) {
			t.Fatal("caller inventory changed")
		}
		if _, e := Overlay(t.Context(), "top", upper, false); !errors.Is(e, f.ErrCorrupt) {
			t.Fatal("ordinary overlay unexpectedly followed a redirect")
		}
	}
	for _, what := range []string{"no-origin", "wrong-volume", "wrong-inode", "wrong-generation", "bad-version", "opaque", "absent", "different-kind", "occupied", "occupied-metacopy"} {
		upper, lower, files := moveFixture(false)
		attrs := upper[1].Xattrs
		origin := attrs["trusted.overlay.origin"]
		switch what {
		case "no-origin":
			delete(attrs, "trusted.overlay.origin")
		case "bad-version":
			origin[0] = 9
		case "wrong-volume":
			origin[5]++
		case "wrong-inode":
			origin[21]++
		case "wrong-generation":
			origin[25]++
		case "opaque":
			attrs["trusted.overlay.opaque"] = []byte("y")
		case "absent":
			lower = Layer{ID: "base", Missing: true}
		case "different-kind":
			lower.Entries = lower.Entries[:1]
			lower.Entries[0].Kind = Special
		case "occupied", "occupied-metacopy":
			dst := lower.Entries[0]
			dst.Path = "current"
			dst.Key.Object = "33"
			body := lower.Entries[1]
			body.Path = "current/report"
			body.Key.Object = "34"
			lower.Entries = append(lower.Entries, dst, body)
			files[Reference{Layer: "base", Key: body.Key}] = f.Object{Key: body.Key, Status: f.Live, Size: 1, Runs: []f.Run{{Span: f.Span{Length: 1}, State: f.Data, Member: "wrong"}}}
			if what == "occupied-metacopy" {
				key := f.Key{Volume: "top", Object: "40"}
				upper = append(upper, Node{Path: "current/report", Kind: File, Key: key, Size: 1, Xattrs: map[string][]byte{"trusted.overlay.metacopy": nil}})
				files[Reference{Layer: "top", Key: key}] = f.Object{Key: key, Status: f.Live, Size: 1}
			}
		}
		got, issues, e := BindDirectoryMoves(t.Context(), "vol", "top", upper, lower, files)
		if e != nil || len(issues) != 1 || issues[0].Result != "withheld" {
			t.Fatal(what, e, issues)
		}
		for _, x := range got {
			if x.DataLayer != "" || x.Unresolved == "" {
				t.Fatal(what, x)
			}
			for _, link := range x.Links {
				if link.Proven || link.Visibility == f.Visible {
					t.Fatal(what, link)
				}
			}
		}
	}
}

func TestDirectoryRedirectStructure(t *testing.T) {
	for _, s := range []string{"", ".", "..", "/", "//a", "./x", "/a//b", "/../x", "a/b", "/a/", "/a/./b", "a:b", "a\\b", "/a\x00b", "\xff", "\uFFFD", strings.Repeat("a", 256), "/" + strings.Repeat("a", 256)} {
		if _, e := moveSource("parent/target", []byte(s)); e == nil {
			t.Fatal(s)
		}
	}
	for _, pair := range [][2]string{{"source", "parent/source"}, {"/source", "source"}, {"/p/q", "p/q"}, {"中文", "parent/中文"}} {
		if out, e := moveSource("parent/target", []byte(pair[0])); e != nil || out != pair[1] {
			t.Fatal(pair, e, out)
		}
	}
	for _, caseID := range []string{"file", "not-hidden", "duplicate", "self", "overlap", "indirect", "root", "user", "special", "mixed", "nested", "cycle"} {
		up, low, files := moveFixture(false)
		move := up[1]
		switch caseID {
		case "file":
			up[1].Kind = File
		case "not-hidden":
			up = up[1:]
		case "duplicate":
			move.Path = "copy"
			up = append(up, move)
		case "self":
			move.Xattrs["trusted.overlay.redirect"] = []byte("current")
		case "overlap":
			move.Xattrs["trusted.overlay.redirect"] = []byte("/current/lower")
		case "indirect":
			move.Xattrs["trusted.overlay.redirect"] = []byte("parent/child")
		case "root":
			up[1].Path = "."
		case "user":
			move.Xattrs["user.overlay.redirect"] = []byte("other")
		case "special":
			up[1].Kind = Special
		case "mixed":
			move.Xattrs["trusted.overlay.whiteout"] = nil
		case "nested":
			move.Path = "current/new"
			move.Xattrs = map[string][]byte{"trusted.overlay.redirect": []byte("old")}
			up = append(up, move)
		case "cycle":
			move.Path = "previous"
			move.Xattrs = map[string][]byte{"trusted.overlay.redirect": []byte("/current")}
			up[0] = move
		}
		if out, _, e := BindDirectoryMoves(t.Context(), "v", "top", up, low, files); !errors.Is(e, f.ErrCorrupt) || out != nil {
			t.Fatal(caseID, e, out)
		}
	}
	up, low, files := moveFixture(false)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if out, _, e := BindDirectoryMoves(ctx, "vol", "top", up, low, files); !errors.Is(e, context.Canceled) || out != nil {
		t.Fatal("canceled", e)
	}
	for i := 0; i < 96; i++ {
		up = append(up, Node{Path: fmt.Sprintf("dest-%d", i), Kind: Directory, Key: up[1].Key, Xattrs: map[string][]byte{"trusted.overlay.redirect": []byte(fmt.Sprintf("src-%d", i))}})
	}
	if out, _, e := BindDirectoryMoves(t.Context(), "vol", "top", up, low, files); !errors.Is(e, f.ErrBudget) || out != nil {
		t.Fatal("budget", e)
	}
}

func TestMoveOrder(t *testing.T) {
	rng := rand.New(rand.NewPCG(1221, 2026))
	for i := 0; i < 10000; i++ {
		up, low, files := moveFixture(i%2 == 0)
		n := fmt.Sprintf("目录-%d", rng.Uint64())
		up[1].Path = n
		if i%4 < 2 {
			up[1].Xattrs["trusted.overlay.redirect"] = []byte("previous")
		}
		if i%3 == 0 {
			slices.Reverse(up)
		}
		if i%5 == 0 {
			slices.Reverse(low.Entries)
		}
		got, issues, e := BindDirectoryMoves(t.Context(), "vol", "top", up, low, files)
		if e != nil || len(issues) != 0 || len(got) != 1 || len(got[0].Links) != 2 || got[0].Links[0].Visibility != f.Hidden || got[0].Links[1].Path != n+"/report" || !got[0].Links[1].Proven {
			t.Fatal(i, e, issues, got)
		}
	}
}

func FuzzMoveSource(fz *testing.F) {
	for _, s := range []string{"../test", "/a/b", "//c", "hello", "."} {
		fz.Add(s)
	}
	fz.Fuzz(func(t *testing.T, s string) {
		out, e := moveSource("safe/dir", []byte(s))
		if e != nil {
			return
		}
		if !safeName(out) || len(s) == 0 || len(s) > 256 {
			t.Fatal(out)
		}
		if s[0] == '/' {
			if out != s[1:] {
				t.Fatal(out)
			}
		} else if out != "safe/"+s || strings.Contains(s, "/") {
			t.Fatal(out)
		}
	})
}
