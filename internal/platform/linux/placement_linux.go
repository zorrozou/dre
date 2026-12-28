package linux

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"

	c "github.com/zorrozou/dre/internal/contracts"
)

const maxStorageNodes = 128

// A path on a partition belongs to the whole disk. MD and device mapper
// volumes may in turn share any of their component disks. Keep every
// intermediate disk in the set so that an alias cannot obscure an overlap.
type component struct {
	key      string
	revision string
	parents  []string
}

type traversal struct {
	active  map[string]bool
	seen    map[string]component
	resolve func(string) (component, error)
}

func newTraversal(f func(string) (component, error)) *traversal {
	return &traversal{map[string]bool{}, map[string]component{}, f}
}

func (w *traversal) walk(id string) error {
	if w.active[id] {
		return fmt.Errorf("%w: storage cycle", c.ErrUnsafe)
	}
	if _, ok := w.seen[id]; ok {
		return nil
	}
	if len(w.seen) >= maxStorageNodes {
		return fmt.Errorf("%w: storage fanout", c.ErrUnsafe)
	}
	item, e := w.resolve(id)
	if e != nil {
		return e
	}
	if item.key == "" || item.revision == "" || len(item.parents) > maxStorageNodes {
		return c.ErrUnsafe
	}
	w.active[id] = true
	w.seen[id] = item
	for _, dep := range item.parents {
		if e = w.walk(dep); e != nil {
			return e
		}
	}
	delete(w.active, id)
	return nil
}

func isolation(read, writes map[string]component) (string, error) {
	if len(read) == 0 || len(writes) == 0 {
		return "", c.ErrUnsafe
	}
	protected := map[string]bool{}
	for _, a := range read {
		protected[a.key] = true
	}
	for _, b := range writes {
		if protected[b.key] {
			return "", fmt.Errorf("%w: source and destination share backing storage", c.ErrUnsafe)
		}
	}
	hash := sha256.New()
	for i, side := range []map[string]component{read, writes} {
		ids := make([]string, 0, len(side))
		for id := range side {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			x := side[id]
			parents := append([]string(nil), x.parents...)
			sort.Strings(parents)
			fmt.Fprintf(hash, "%d %q %q %q %q\n", i, id, x.key, x.revision, parents)
		}
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func validDev(id string) bool {
	a, b, ok := strings.Cut(id, ":")
	if !ok {
		return false
	}
	for _, s := range []string{a, b} {
		n, e := strconv.ParseUint(s, 10, 32)
		if e != nil || strconv.FormatUint(n, 10) != s {
			return false
		}
	}
	return true
}

// Filesystem reports only a supported local device or an independently
// identifiable tmpfs. An overlay, network mount, or filesystem with an
// unenumerated device set must not silently be treated as separate.
func Filesystem(path string, fi os.FileInfo) (string, error) {
	var fs syscall.Statfs_t
	if e := syscall.Statfs(path, &fs); e != nil {
		return "", e
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return "", c.ErrUnsafe
	}
	now, e := os.Lstat(path)
	if e != nil || !os.SameFile(fi, now) {
		return "", c.ErrIdentity
	}
	id := number(uint64(st.Dev))
	switch fs.Type {
	case 0x01021994: // tmpfs
		if strings.HasPrefix(id, "0:") {
			return "tmp/" + id, nil
		}
	case 0xef53, 0x58465342: // ext family and XFS
		if !strings.HasPrefix(id, "0:") {
			return id, nil
		}
	}
	return "", fmt.Errorf("%w: unconfirmed local backing filesystem", c.ErrUnsafe)
}

func dependencies(diskPath string) ([]string, error) {
	dir := diskPath + "/slaves"
	f, e := os.Open(dir)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	names, e := f.Readdirnames(maxStorageNodes + 1)
	if e != nil && e != io.EOF || len(names) > maxStorageNodes {
		return nil, c.ErrUnsafe
	}
	ids := make([]string, 0, len(names))
	for _, name := range names {
		p, e := filepath.EvalSymlinks(filepath.Join(dir, name))
		if e != nil || !strings.HasPrefix(p, "/sys/devices/") {
			return nil, c.ErrUnsafe
		}
		id, e := line(p + "/dev")
		if e != nil || !validDev(id) {
			return nil, c.ErrUnsafe
		}
		real, e := resolve(id)
		if e != nil || real != p {
			return nil, c.ErrIdentity
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func backing(id string, statImage func(string) (string, error)) (component, error) {
	if raw, ok := strings.CutPrefix(id, "tmp/"); ok && validDev(raw) && strings.HasPrefix(raw, "0:") {
		return component{id, id, nil}, nil
	}
	if !validDev(id) {
		return component{}, c.ErrUnsafe
	}
	node, e := resolve(id)
	if e != nil {
		return component{}, e
	}
	whole, e := disk(node)
	if e != nil {
		return component{}, e
	}
	key, e := line(whole + "/dev")
	if e != nil || !validDev(key) {
		return component{}, c.ErrUnsafe
	}
	seq, e := numeric(whole + "/diskseq")
	if e != nil || seq < 1 {
		return component{}, c.ErrUnsafe
	}
	deps, e := dependencies(whole)
	if e != nil {
		return component{}, e
	}
	if strings.HasPrefix(whole, "/sys/devices/virtual/") {
		name := filepath.Base(whole)
		switch {
		case strings.HasPrefix(key, "7:"):
			image, e := line(whole + "/loop/backing_file")
			if e != nil || len(deps) != 0 || statImage == nil || !filepath.IsAbs(image) || strings.HasSuffix(image, " (deleted)") {
				return component{}, c.ErrUnsafe
			}
			base, e := statImage(image)
			if e != nil {
				return component{}, e
			}
			deps = []string{base}
		case strings.HasPrefix(name, "md"), strings.HasPrefix(name, "dm-"):
			if len(deps) == 0 {
				return component{}, c.ErrUnsafe
			}
		default:
			return component{}, fmt.Errorf("%w: unknown storage mapping", c.ErrUnsafe)
		}
	}
	if !match(whole+"/diskseq", strconv.FormatInt(seq, 10)) || !match(node+"/dev", id) {
		return component{}, c.ErrIdentity
	}
	return component{key, strconv.FormatInt(seq, 10), deps}, nil
}

// Placement is a digest of the disjoint backing graphs, not a lock. Its
// inputs must be re-evaluated before committing a job or publishing results.
func Placement(inputs, outputs []string, statImage func(string) (string, error)) (string, error) {
	get := func(id string) (component, error) { return backing(id, statImage) }
	r, w := newTraversal(get), newTraversal(get)
	for _, id := range inputs {
		if e := r.walk(id); e != nil {
			return "", e
		}
	}
	for _, id := range outputs {
		if e := w.walk(id); e != nil {
			return "", e
		}
	}
	return isolation(r.seen, w.seen)
}
