package audit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

// The third polling point in examine is between two reads. Exercise
// changes deterministically without sleeps or polling the filesystem.
type changing struct {
	context.Context
	count  int
	change func()
}

func (x *changing) Err() error {
	x.count++
	if x.count == 3 {
		x.change()
	}
	return x.Context.Err()
}

func TestAuditDuringRead(t *testing.T) {
	for _, label := range []string{"cancel", "renamed", "truncated", "mode", "linked", "grown", "clean"} {
		t.Run(label, func(t *testing.T) {
			dir, e := os.OpenRoot(t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			defer dir.Close()
			data := bytes.Repeat([]byte("lab-only"), 1024)
			name := "one.bin"
			if e := dir.WriteFile(name, data, 0600); e != nil {
				t.Fatal(e)
			}
			sum := sha256.Sum256(data)
			r := c.Receipt{CandidateID: "one", File: name, Logical: c.Span{Length: int64(len(data))}, SHA256: hex.EncodeToString(sum[:]), Verified: true}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			x := &changing{Context: ctx, change: func() {
				var err error
				switch label {
				case "cancel":
					cancel()
				case "renamed":
					if e := dir.Rename(name, "saved.bin"); e != nil {
						t.Fatal(e)
					}
					err = dir.WriteFile(name, data, 0600)
				case "truncated":
					err = dir.WriteFile(name, data[:45], 0600)
				case "mode":
					err = dir.Chmod(name, 0400)
				case "linked":
					err = dir.Link(name, "second.bin")
				case "grown":
					err = dir.WriteFile(name, append(data, 0), 0600)
				}
				if err != nil {
					t.Fatal(err)
				}
			}}
			status, n, err := examine(x, dir, r, make([]byte, 127), nil)
			if label == "cancel" {
				if !errors.Is(err, context.Canceled) || n != 127 || status != "" {
					t.Fatal(n, err, status)
				}
				return
			}
			if err != nil || n > r.Logical.Length || n < 127 || x.count < 3 {
				t.Fatal(n, status, err)
			}
			if label == "clean" {
				if status != "matched" || n != r.Logical.Length {
					t.Fatal(status, n)
				}
			} else if status != "changed" {
				t.Fatal(status, n)
			}
		})
	}
}
