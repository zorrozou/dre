package source

import (
	"errors"
	"fmt"
	"io"

	c "github.com/zorrozou/dre/internal/contracts"
)

// Set checks every open image before committing progress or publishing bytes.
// Missing slots have no path and can never be opened or substituted.
type Set struct {
	placement *placement
	files     map[string]*File
	order     []string
}

func OpenSet(origins []c.Origin) (*Set, error) {
	s := &Set{files: make(map[string]*File)}
	for _, o := range origins {
		if o.ID == "" || s.files[o.ID] != nil {
			s.Close()
			return nil, c.ErrIdentity
		}
		f, e := Open(o)
		if e != nil {
			s.Close()
			return nil, fmt.Errorf("open member %s: %w", o.ID, e)
		}
		s.files[o.ID] = f
		s.order = append(s.order, o.ID)
	}
	if len(s.order) == 0 {
		return nil, c.ErrGrant
	}
	return s, nil
}
func (s *Set) Reader(id string) io.ReaderAt {
	f, ok := s.files[id]
	if !ok {
		return nil
	}
	return f
}
func (s *Set) Check() error {
	for _, id := range s.order {
		if err := s.files[id].Check(); err != nil {
			return fmt.Errorf("member %s: %w", id, err)
		}
	}
	return s.checkPlacement()
}
func (s *Set) Close() error {
	var out error
	for _, id := range s.order {
		out = errors.Join(out, s.files[id].Close())
	}
	return out
}
