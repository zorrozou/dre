// Package readfault provides a synthetic ReaderAt to an isolated lab build.
// The production source package does not import it.
package readfault

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
)

type reader struct {
	io.ReaderAt
	id    string
	lose  [][2]int64
	first sync.Once
}

func Member(src io.ReaderAt, id string) io.ReaderAt {
	var spec map[string][][2]int64
	if os.Getenv("DRE_REMOTE_LAB") != "1" || os.Geteuid() == 0 || json.Unmarshal([]byte(os.Getenv("DRE_LAB_UNREADABLE")), &spec) != nil {
		panic("missing lab fault map")
	}
	if len(spec[id]) == 0 {
		return src
	}
	return &reader{ReaderAt: src, id: id, lose: spec[id]}
}

var errSector = errors.New("synthetic unreadable sector")

func (r *reader) ReadAt(dst []byte, off int64) (int, error) {
	for _, hole := range r.lose {
		if off < hole[0]+hole[1] && hole[0] < off+int64(len(dst)) {
			r.first.Do(func() { fmt.Fprintln(os.Stderr, "IO01b member", r.id, off, len(dst)) })
			for i := range dst {
				dst[i] = 0xe3
			}
			return 0, errSector
		}
	}
	return r.ReaderAt.ReadAt(dst, off)
}
