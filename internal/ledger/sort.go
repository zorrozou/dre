// Package ledger groups historical delivery receipts with bounded sort runs.
// It never opens a source, walks a directory tree or interprets file names.
package ledger

import (
	"bufio"
	"bytes"
	"container/heap"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"hash"
	"io"
	"math"
	"os"
	"slices"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/safefs"
	"github.com/zorrozou/dre/internal/source"
)

const (
	runCapacity = 1 << 18
	maxRuns     = 128
	MaxRecords  = runCapacity * maxRuns
	MaxSources  = 1024
	recordSize  = 80
)

const (
	Mapped     byte = 1
	Structured byte = 2
	Verified   byte = 3
	Matched    byte = 4
	Shared     byte = 8
	GradeMask       = 3
)

type Location struct {
	Source, Receipt int
	Flags           byte
}

func (l Location) valid() bool {
	return l.Source >= 0 && l.Source < MaxSources && l.Receipt >= 0 && l.Receipt <= math.MaxInt32 &&
		l.Flags&GradeMask != 0 && l.Flags & ^byte(GradeMask|Matched|Shared) == 0
}
func (l Location) before(r Location) bool {
	return l.Source < r.Source || l.Source == r.Source && l.Receipt < r.Receipt
}

type Key struct {
	Digest [32]byte
	Size   int64
}

func (k Key) before(b Key) bool {
	cmp := bytes.Compare(k.Digest[:], b.Digest[:])
	return cmp < 0 || cmp == 0 && k.Size < b.Size
}
func putKey(dst []byte, k Key) {
	copy(dst, k.Digest[:])
	binary.BigEndian.PutUint64(dst[32:40], uint64(k.Size))
}
func getKey(src []byte) Key {
	return Key{[32]byte(src[:32]), int64(binary.BigEndian.Uint64(src[32:40]))}
}

// Sorting by the whole record places an object's locations together and
// orders them by source and receipt. Labels form a second, disjoint stream.
type record [recordSize]byte

type Stream struct {
	ctx                context.Context
	root               *os.Root
	limit, written     int64
	buf                []record
	runs               []*run
	current            Key
	last               Location
	whole              int
	labels, wholeBytes int64
}

func (s *Stream) Whole(k Key, l Location) error {
	if !l.valid() || k.Size < 0 || s.whole != 0 && !s.last.before(l) {
		return c.ErrCorrupt
	}
	if k.Size > math.MaxInt64-s.wholeBytes {
		return c.ErrBudget
	}
	var r record
	putKey(r[1:41], k)
	putLocation(r[41:53], l)
	if err := s.push(r); err != nil {
		return err
	}
	s.last = l
	s.current = k
	s.whole++
	s.wholeBytes += k.Size
	return nil
}

// Label hashes both lengths and both original byte sequences. Neither
// untrusted name is persisted, including in the temporary sort runs.
func (s *Stream) Label(path, stream string) error {
	if s.whole == 0 || len(path) == 0 || len(path) > 4096 || len(stream) > 1024 {
		return c.ErrCorrupt
	}
	var r record
	r[0] = 1
	var n [8]byte
	binary.BigEndian.PutUint32(n[:4], uint32(len(path)))
	binary.BigEndian.PutUint32(n[4:], uint32(len(stream)))
	h := sha256.New()
	h.Write(n[:])
	io.WriteString(h, path)
	io.WriteString(h, stream)
	h.Sum(r[1:1])
	putKey(r[33:73], s.current)
	if err := s.push(r); err != nil {
		return err
	}
	s.labels++
	return nil
}

func (s *Stream) push(r record) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if len(s.buf) == cap(s.buf) {
		if err := s.spill(); err != nil {
			return err
		}
	}
	if len(s.runs) >= maxRuns {
		return c.ErrBudget
	}
	s.buf = append(s.buf, r)
	return nil
}

type run struct {
	name     string
	original os.FileInfo
	digest   [32]byte
	count    int
	file     *os.File
	reader   *bufio.Reader
	hash     hash.Hash
	rec      record
}

func (s *Stream) write(w io.Writer, b []byte) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if int64(len(b)) > s.limit-s.written {
		return c.ErrBudget
	}
	n, err := w.Write(b)
	s.written += int64(n)
	if err == nil && n != len(b) {
		return io.ErrShortWrite
	}
	return err
}

func (s *Stream) spill() error {
	if len(s.buf) == 0 {
		return nil
	}
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if len(s.runs) >= maxRuns || int64(len(s.buf))*recordSize > s.limit-s.written {
		return c.ErrBudget
	}
	slices.SortFunc(s.buf, func(a, b record) int { return bytes.Compare(a[:], b[:]) })
	f, name, err := safefs.Temp(s.root)
	if err != nil {
		return err
	}
	a := &run{name: name, count: len(s.buf)}
	s.runs = append(s.runs, a)
	a.original, err = f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	h := sha256.New()
	writer := bufio.NewWriterSize(io.MultiWriter(f, h), 128<<10)
	for i := range s.buf {
		if err = s.write(writer, s.buf[i][:]); err != nil {
			break
		}
	}
	if err == nil {
		err = writer.Flush()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	copy(a.digest[:], h.Sum(nil))
	s.buf = s.buf[:0]
	return nil
}

func (a *run) open(root *os.Root) error {
	f, err := safefs.OpenRegular(root, a.name)
	if err != nil {
		return err
	}
	a.file = f
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(a.original, st) || st.Size() != int64(a.count)*recordSize {
		return c.ErrCorrupt
	}
	a.hash = sha256.New()
	a.reader = bufio.NewReaderSize(io.TeeReader(f, a.hash), 64<<10)
	return nil
}

func (a *run) read() error {
	if _, err := io.ReadFull(a.reader, a.rec[:]); err != nil {
		return c.ErrCorrupt
	}
	a.count--
	return nil
}

func (a *run) finish() error {
	if _, err := a.reader.ReadByte(); err != io.EOF || !bytes.Equal(a.hash.Sum(nil), a.digest[:]) {
		return c.ErrCorrupt
	}
	err := a.file.Close()
	a.file = nil
	return err
}

// Never remove an unrelated file that acquired a temporary name.
func discard(root *os.Root, name string, st os.FileInfo) error {
	cur, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if st == nil || !cur.Mode().IsRegular() || !os.SameFile(st, cur) {
		return c.ErrIdentity
	}
	return root.Remove(name)
}
func (s *Stream) cleanup() error {
	var first error
	for _, a := range s.runs {
		if a.file != nil {
			a.file.Close()
			a.file = nil
		}
		if a.name == "" {
			continue
		}
		if err := discard(s.root, a.name, a.original); err != nil && first == nil {
			first = err
		}
		a.name = ""
	}
	return first
}

type heads []*run

func (h heads) Len() int           { return len(h) }
func (h heads) Less(i, j int) bool { return bytes.Compare(h[i].rec[:], h[j].rec[:]) < 0 }
func (h heads) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *heads) Push(v any)        { *h = append(*h, v.(*run)) }
func (h *heads) Pop() any          { a := *h; v := a[len(a)-1]; *h = a[:len(a)-1]; return v }

func (s *Stream) merge(emit func(*record) error) error {
	var h heads
	for _, a := range s.runs {
		if err := s.ctx.Err(); err != nil {
			return err
		}
		if err := a.open(s.root); err != nil {
			return err
		}
		if err := a.read(); err != nil {
			return err
		}
		h = append(h, a)
	}
	heap.Init(&h)
	for len(h) > 0 {
		if err := s.ctx.Err(); err != nil {
			return err
		}
		a := h[0]
		if err := emit(&a.rec); err != nil {
			return err
		}
		if a.count == 0 {
			if err := a.finish(); err != nil {
				return err
			}
			heap.Pop(&h)
		} else {
			if err := a.read(); err != nil {
				return err
			}
			heap.Fix(&h, 0)
		}
	}
	return s.cleanup()
}

func openWork(work string) (*os.Root, error) {
	dir, id, err := source.Directory(work)
	if err != nil {
		return nil, err
	}
	return source.OpenRoot(dir, id)
}
