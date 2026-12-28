package job

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/safefs"
	"github.com/zorrozou/dre/internal/source"
)

// pageRef names a complete immutable object in this job directory.
// Filenames never come from a checkpoint. A page must be durable before
// the single replace of state.json can make it reachable by readers.
type pageRef struct {
	Digest string `json:"digest"`
	Size   int    `json:"size"`
}

func (p pageRef) name() string         { return "page-" + p.Digest + ".json" }
func (p pageRef) valid(limit int) bool { return ValidID(p.Digest) && p.Size > 0 && p.Size <= limit }
func (p pageRef) read(r *os.Root, limit int) ([]byte, error) {
	if !p.valid(limit) {
		return nil, c.ErrCorrupt
	}
	f, e := safefs.OpenRegular(r, p.name())
	if e != nil {
		return nil, e
	}
	defer f.Close()
	a, e := f.Stat()
	if e != nil {
		return nil, e
	}
	if a.Size() != int64(p.Size) {
		return nil, c.ErrCorrupt
	}
	b, e := io.ReadAll(io.LimitReader(f, a.Size()+1))
	if e != nil {
		return nil, e
	}
	z, e := f.Stat()
	if e != nil {
		return nil, e
	}
	if !source.Unchanged(a, z) || len(b) != p.Size || checksum(b) != p.Digest {
		return nil, c.ErrCorrupt
	}
	return b, nil
}

var errInline = errors.New("inline checkpoint required")

func (s *Store) page(data any, limit int) (pageRef, error) {
	var empty pageRef
	if s.lock == nil {
		return empty, c.ErrGrant
	}
	b, e := json.Marshal(data)
	if e != nil {
		return empty, e
	}
	if len(b) > limit {
		return empty, errInline
	}
	p := pageRef{Digest: checksum(b), Size: len(b)}
	already, e := p.read(s.root, limit)
	if e == nil {
		if !bytes.Equal(b, already) {
			return empty, c.ErrCorrupt
		}
		return p, nil
	}
	if !errors.Is(e, os.ErrNotExist) {
		return empty, e
	}
	f, tmp, e := safefs.Temp(s.root)
	if e != nil {
		return empty, e
	}
	defer func() {
		if tmp != "" {
			s.root.Remove(tmp)
		}
	}()
	if _, e = f.Write(b); e == nil {
		e = f.Sync()
	}
	if closed := f.Close(); e == nil {
		e = closed
	}
	if e != nil {
		return empty, e
	}
	// Never replace a conflicting object. A work filesystem that cannot
	// create a hard link can still use the original inline representation.
	if e = s.root.Link(tmp, p.name()); e != nil {
		if errors.Is(e, os.ErrExist) {
			return empty, c.ErrConflict
		}
		return empty, errInline
	}
	if e = s.root.Remove(tmp); e != nil {
		return empty, e
	}
	tmp = ""
	if e = safefs.SyncDir(s.root); e != nil {
		return empty, e
	}
	got, e := p.read(s.root, limit)
	if e != nil {
		return empty, e
	}
	if !bytes.Equal(b, got) {
		return empty, c.ErrCorrupt
	}
	return p, nil
}
