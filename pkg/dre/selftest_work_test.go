package dre

import (
	"context"
	"errors"
	"github.com/zorrozou/dre/internal/selfcheck"
	"os"
	"testing"
)

func TestWorkspaceInterruption(t *testing.T) {
	for stop := 0; stop < 4; stop++ {
		root := t.TempDir()
		b, e := selfcheck.NewScratch(root)
		if e != nil {
			t.Fatal(e)
		}
		s := testWorkspace{box: b, body: selfcheck.Gzip()}
		img := selfcheck.Image(s.body)
		s.size = int64(len(img))
		s.pin = MemberDigest{ID: "data", SHA256: checkDigest(img)}
		if e = b.Init(img); e != nil {
			t.Fatal(e)
		}
		for i, op := range []func(context.Context) error{s.preview, s.deliver, s.resume, s.verify} {
			child, cancel := context.WithCancel(t.Context())
			if i == stop {
				cancel()
			}
			e = op(child)
			cancel()
			if i == stop {
				if !errors.Is(e, context.Canceled) {
					t.Fatal(i, e)
				}
				break
			}
			if e != nil {
				t.Fatal(i, e)
			}
		}
		if e = b.Close(); e != nil {
			t.Fatal(stop, e)
		}
		if files, e := os.ReadDir(root); e != nil || len(files) != 0 {
			t.Fatal(files, e)
		}
	}
}
