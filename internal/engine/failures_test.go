package engine_test

import (
	"bytes"
	"context"
	"errors"
	"github.com/zorrozou/dre/internal/engine"
	"github.com/zorrozou/dre/internal/testkit"
	d "github.com/zorrozou/dre/pkg/dre"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestFullDuringStaging(t *testing.T) {
	body := testkit.Envelope(4272)
	q := sample(t, body)
	p, g := plan(t, q)
	ctx := context.Background()
	r, e := engine.Run(ctx, p, g, false, func(at string) error {
		if at == "writing" {
			return syscall.ENOSPC
		}
		return nil
	})
	if !errors.Is(e, syscall.ENOSPC) || r.Summary.Written != 0 || len(r.Receipts) != 0 {
		t.Fatal(e, r)
	}
	files, err := os.ReadDir(target(p, ""))
	if err != nil || len(files) > 0 {
		t.Fatal(err, files)
	}
	r, e = d.Resume(ctx, p, g)
	if e != nil || len(r.Receipts) != 1 || !bytes.Equal(read(t, target(p, r.Receipts[0].File)), body) {
		t.Fatal(e, r)
	}
}
func TestChangedDuringStage(t *testing.T) {
	for _, when := range []string{"reserved", "writing", "intent"} {
		t.Run(when, func(t *testing.T) {
			q := sample(t, testkit.Envelope(4272))
			p, g := plan(t, q)
			ctx := context.Background()
			var tamper string
			victim := testkit.Envelope(4272)
			replaced := errors.New("stage replaced")
			_, e := engine.Run(ctx, p, g, false, func(at string) error {
				if at != when {
					return nil
				}
				files, err := os.ReadDir(target(p, ""))
				if err != nil || len(files) != 1 {
					t.Fatal(err, files)
				}
				tamper = target(p, files[0].Name())
				if err = os.Rename(tamper, filepath.Join(filepath.Dir(q.Source), "old")); err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(tamper, victim, 0600); err != nil {
					t.Fatal(err)
				}
				return replaced
			})
			if !errors.Is(e, replaced) {
				t.Fatal(e)
			}
			r, e := d.Resume(ctx, p, g)
			if e == nil || len(r.Receipts) != 0 || !bytes.Equal(read(t, tamper), victim) {
				t.Fatal(e, r)
			}
		})
	}
}
