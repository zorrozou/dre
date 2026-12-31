package ledger

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func fingerprint(i int) [32]byte {
	var id [8]byte
	binary.BigEndian.PutUint64(id[:], uint64(i))
	return sha256.Sum256(id[:])
}

func samples(n, d int) Collect {
	return func(s *Stream) (json.RawMessage, error) {
		for i := 0; i < n; i++ {
			k := Key{Digest: fingerprint(i % d), Size: int64(i % d)}
			flag := byte(i%3 + 1)
			if i%7 == 0 {
				flag |= Matched
			}
			if i%11 == 0 {
				flag |= Shared
			}
			if err := s.Whole(k, Location{i / 10000, i % 10000, flag}); err != nil {
				return nil, err
			}
			if err := s.Label("private-name-"+strconv.Itoa(i%d), ""); err != nil {
				return nil, err
			}
		}
		return json.RawMessage(`[{}]`), nil
	}
}

func TestLedgerRoundTrip(t *testing.T) {
	ctx := t.Context()
	work := t.TempDir()
	a, err := build(ctx, work, 1<<28, samples(11003, 6701), 241)
	if err != nil {
		t.Fatal(err)
	}
	if a.Info.Whole != 11003 || a.Info.Contents != 6701 || a.Info.DuplicateGroups != 4302 || a.Info.DistinctLabels != 6701 || a.Info.Conflicts != 0 || a.Size <= 0 || a.Written != a.Size+2*11003*recordSize || a.Reused {
		t.Fatal(a)
	}
	b, err := build(ctx, work, a.Written, samples(11003, 6701), 1202)
	if err != nil || !b.Reused || a.ID != b.ID || a.Size != b.Size || a.Info != b.Info {
		t.Fatal(b, err)
	}
	if _, err = build(ctx, work, a.Written-1, samples(11003, 6701), 380); !errors.Is(err, c.ErrBudget) {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(work); err != nil || len(entries) != 1 {
		t.Fatal(entries, err)
	}
	err = Read(ctx, work, a.ID, func(r *Reader) error {
		count := 0
		if err := r.Check(ctx, func(l Location, size int64) error { count++; return nil }); err != nil {
			return err
		}
		if count != 11003 || r.ReadBytes() != r.Size() {
			t.Fatal(count, r.ReadBytes(), r.Size())
		}
		for _, i := range []int{0, 1, 2, 2308, 4301, 4302, 6700, 6701, 8000} {
			lo, hi, e := r.Find(ctx, fingerprint(i))
			if e != nil {
				return e
			}
			if i >= 6701 {
				if lo != hi {
					t.Fatal(i, lo, hi)
				}
				continue
			}
			if hi != lo+1 {
				t.Fatal(i, lo, hi)
			}
			g, e := r.Group(ctx, lo)
			if e != nil {
				return e
			}
			if g.Size != int64(i) || g.FirstReceipt != i || g.FirstSource != 0 || g.Copies != 1+boolInt(i < 4302) {
				t.Fatal(g)
			}
			for j := 0; j < g.Copies; j++ {
				l, e := r.Location(ctx, g.Start+j)
				if e != nil {
					return e
				}
				if l.Source*10000+l.Receipt != i+j*6701 {
					t.Fatal(l)
				}
			}
		}
		if _, e := r.Location(ctx, -1); !errors.Is(e, c.ErrRange) {
			t.Fatal(e)
		}
		if _, e := r.Group(ctx, a.Info.Contents); !errors.Is(e, c.ErrRange) {
			t.Fatal(e)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func TestLedgerBoundaries(t *testing.T) {
	for _, n := range []int{0, 1, rowsPerPage - 1, rowsPerPage, rowsPerPage + 1, 2*rowsPerPage + 1} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			ctx := t.Context()
			work := t.TempDir()
			a, err := build(ctx, work, 1<<28, func(s *Stream) (json.RawMessage, error) {
				for i := 0; i < n; i++ {
					// Equal hashes with unequal lengths must keep distinct identities.
					if err := s.Whole(Key{Size: int64(i)}, Location{0, i, Mapped}); err != nil {
						return nil, err
					}
					if err := s.Label("dir/private", "alt"); err != nil {
						return nil, err
					}
				}
				return []byte("[1]"), nil
			}, 256)
			if err != nil {
				t.Fatal(err)
			}
			if a.Info.Conflicts != boolInt(n > 1) || a.Info.Contents != n {
				t.Fatal(a)
			}
			err = Read(ctx, work, a.ID, func(r *Reader) error {
				lo, hi, err := r.Find(ctx, [32]byte{})
				if lo != 0 || hi != n {
					t.Fatal(lo, hi, n)
				}
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestLedgerSpillGuards(t *testing.T) {
	work := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	for _, kind := range []string{"changed", "truncate", "replaced", "too-many", "cancel"} {
		t.Run(kind, func(t *testing.T) {
			dir := filepath.Join(work, kind)
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			_, err := build(ctx, dir, 1<<23, func(s *Stream) (json.RawMessage, error) {
				if kind == "too-many" {
					return samples(maxRuns+1, maxRuns+1)(s)
				}
				b, e := samples(4, 2)(s)
				if e != nil {
					return nil, e
				}
				path := filepath.Join(dir, s.runs[0].name)
				switch kind {
				case "changed":
					raw, err := os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					raw[len(raw)-1] ^= 1
					e = os.WriteFile(path, raw, 0600)
				case "truncate":
					e = os.Truncate(path, 1)
				case "replaced":
					if err := os.Rename(path, path+".old"); err != nil {
						t.Fatal(err)
					}
					e = os.WriteFile(path, []byte("external"), 0600)
				case "cancel":
					cancel()
				}
				if e != nil {
					t.Fatal(e)
				}
				return b, nil
			}, 1)
			if err == nil {
				t.Fatal(kind)
			}
			if kind == "too-many" && !errors.Is(err, c.ErrBudget) {
				t.Fatal(err)
			}
			if kind == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			entries, e := os.ReadDir(dir)
			if e != nil || len(entries) != 2*boolInt(kind == "replaced") {
				t.Fatal(entries, e)
			}
			if kind == "replaced" {
				if b, e := os.ReadFile(filepath.Join(dir, entries[0].Name())); e != nil || string(b) != "external" {
					t.Fatal(string(b), e)
				}
			}
		})
	}
}

func TestLedgerDamage(t *testing.T) {
	ctx := t.Context()
	work := t.TempDir()
	res, err := build(ctx, work, 1<<26, samples(9000, 5100), 512)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(work, name(res.ID))
	data, err := os.ReadFile(path)
	if err != nil || bytes.Contains(data, []byte("private-name")) {
		t.Fatal(err)
	}
	for _, where := range []int{0, 12, locationWidth * rowsPerPage, groupWidth * rowsPerPage, len(data) - trailerSize - 1, len(data) - 9, len(data) - 1} {
		data[where] ^= 1
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		err = Read(ctx, work, res.ID, func(r *Reader) error { return r.Check(ctx, nil) })
		if !errors.Is(err, c.ErrCorrupt) {
			t.Fatal(where, err)
		}
		if _, err = build(ctx, work, 1<<26, samples(9000, 5100), 512); err == nil {
			t.Fatal("replaced conflicting catalog", where)
		}
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(data, got) {
			t.Fatal(err)
		}
		data[where] ^= 1
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	err = Read(ctx, work, res.ID, func(r *Reader) error {
		if err := os.Rename(path, path+".old"); err != nil {
			return err
		}
		return os.WriteFile(path, data, 0600)
	})
	if !errors.Is(err, c.ErrIdentity) {
		t.Fatal(err)
	}
}

func TestLedgerInputs(t *testing.T) {
	ctx := t.Context()
	work := t.TempDir()
	for _, kind := range []string{"order", "no-owner", "source", "flags", "negative", "overflow", "path"} {
		_, err := build(ctx, work, 1<<20, func(s *Stream) (json.RawMessage, error) {
			if kind == "no-owner" {
				return nil, s.Label("x", "")
			}
			if err := s.Whole(Key{Size: 1}, Location{0, 1, Mapped}); err != nil {
				return nil, err
			}
			k, l := Key{}, Location{0, 2, Structured}
			switch kind {
			case "order":
				l.Receipt = 1
			case "source":
				l.Source = MaxSources
			case "flags":
				l.Flags = 16
			case "negative":
				k.Size = -1
			case "overflow":
				k.Size = math.MaxInt64
			case "path":
				return nil, s.Label("", "x")
			}
			return []byte("[1]"), s.Whole(k, l)
		}, 2)
		if err == nil {
			t.Fatal(kind)
		}
	}
	if entries, err := os.ReadDir(work); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
}

func TestLedgerScale(t *testing.T) {
	if os.Getenv("DRE_LEDGER_SCALE") != "1" {
		t.Skip("large external sort")
	}
	const n, d = 10000000, 7000000
	work := t.TempDir()
	ctx := t.Context()
	a, err := Build(ctx, work, 3<<30, samples(n, d))
	if err != nil {
		t.Fatal(err)
	}
	if a.Info.Whole != n || a.Info.Contents != d || a.Info.DuplicateGroups != n-d || a.Info.DistinctLabels != d || a.Info.ContentBytes != d*(d-1)/2 || a.Info.Conflicts != 0 {
		t.Fatal(a)
	}
	var reads int64
	err = Read(ctx, work, a.ID, func(r *Reader) error {
		lo, hi, err := r.Find(ctx, fingerprint(17654))
		if err != nil {
			return err
		}
		g, err := r.Group(ctx, lo)
		if err != nil {
			return err
		}
		if hi-lo != 1 || g.Copies != 2 || g.Size != 17654 {
			t.Fatal(g)
		}
		for j := 0; j < 2; j++ {
			l, err := r.Location(ctx, g.Start+j)
			if err != nil || l.Source*10000+l.Receipt != 17654+j*d {
				t.Fatal(l, err)
			}
		}
		reads = r.ReadBytes()
		return nil
	})
	if err != nil || reads > 8<<20 {
		t.Fatal(reads, err)
	}
	fmt.Println("ledger scale", n, d, a.Size, a.Written, reads, a.Info.ContentBytes)
}

func FuzzLedgerPages(fz *testing.F) {
	fz.Add(int64(600), int64(0), int64(100), uint16(2), uint16(5))
	fz.Add(int64(104), int64(0), int64(80), uint16(1), uint16(2))
	fz.Fuzz(func(t *testing.T, total, group, loc int64, n, k uint16) {
		h := digest(nil)
		d := directory{Format: magic, Sources: []byte("[1]"), Info: Info{Contents: int(n), Whole: int(k)}, Groups: []pageRef{{group, h}}, Locations: []pageRef{{loc, h}}}
		if d.valid(total) {
			if n == 0 || n > rowsPerPage || k > rowsPerPage || n > k || total != int64(n)*groupWidth+int64(k)*locationWidth ||
				!(group == 0 && loc == int64(n)*groupWidth || loc == 0 && group == int64(k)*locationWidth) {
				t.Fatal(total, d)
			}
		}
	})
}

func TestLedgerAbruptExit(t *testing.T) {
	if os.Getenv("DRE_LEDGER_CHILD") == "spill" {
		_, err := build(t.Context(), ".", 1<<23, func(s *Stream) (json.RawMessage, error) {
			if _, err := samples(5, 2)(s); err != nil {
				return nil, err
			}
			if len(s.runs) != 2 {
				t.Fatal("sort run count", len(s.runs))
			}
			os.Exit(72)
			return nil, nil
		}, 4)
		t.Fatal(err)
	}
	work := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestLedgerAbruptExit$")
	cmd.Dir = work
	cmd.Env = append(os.Environ(), "DRE_LEDGER_CHILD=spill")
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 72 {
		t.Fatal(err, string(out))
	}
	entries, err := os.ReadDir(work)
	if err != nil || len(entries) != 2 {
		t.Fatal(entries, err)
	}
	old := map[string][]byte{}
	for _, f := range entries {
		if filepath.Ext(f.Name()) != ".tmp" {
			t.Fatal(f.Name())
		}
		b, e := os.ReadFile(filepath.Join(work, f.Name()))
		if e != nil || len(b) != 4*recordSize || bytes.Contains(b, []byte("private-name-")) {
			t.Fatal(e)
		}
		old[f.Name()] = b
	}
	for i := 0; i < 2; i++ {
		r, e := build(t.Context(), work, 1<<23, samples(5, 2), 4)
		if e != nil || r.Info.Contents != 2 || r.Reused != (i == 1) {
			t.Fatal(r, e)
		}
	}
	for file, b := range old {
		if now, e := os.ReadFile(filepath.Join(work, file)); e != nil || !bytes.Equal(now, b) {
			t.Fatal(e)
		}
	}
	files, err := os.ReadDir(work)
	if err != nil || len(files) != 3 {
		t.Fatal(err, files)
	}
}
