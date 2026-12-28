package selfcheck

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/job"
	"github.com/zorrozou/dre/internal/safefs"
	bound "github.com/zorrozou/dre/internal/source"
	"os"
	"path/filepath"
)

// Scratch holds only the directory exclusively created by this process.
// All removals use an anchored root, an allowlist and non-recursive Remove.
type Scratch struct {
	parent, child  *os.Root
	name, where    string
	created, image os.FileInfo
	dirs           map[string]os.FileInfo
	jobs           []string
	outputs        map[string][]string
}

func NewScratch(path string) (*Scratch, error) {
	abs, id, e := bound.Directory(path)
	if e != nil {
		return nil, e
	}
	r, e := bound.OpenRoot(abs, id)
	if e != nil {
		return nil, e
	}
	var random [16]byte
	if _, e = rand.Read(random[:]); e != nil {
		r.Close()
		return nil, e
	}
	name := ".dre-test-" + hex.EncodeToString(random[:])
	if e = r.Mkdir(name, 0700); e != nil {
		r.Close()
		return nil, e
	}
	child, e := bound.Subdir(r, name, false)
	if e != nil {
		r.Close()
		return nil, e
	}
	info, e := child.Stat(".")
	if e != nil {
		child.Close()
		r.Close()
		return nil, e
	}
	return &Scratch{parent: r, child: child, name: name, where: filepath.Join(abs, name), created: info, dirs: map[string]os.FileInfo{}, outputs: map[string][]string{}}, nil
}
func (s *Scratch) Init(body []byte) error {
	for _, name := range []string{"work", "out"} {
		if e := s.child.Mkdir(name, 0700); e != nil {
			return e
		}
		st, e := s.child.Lstat(name)
		if e != nil {
			return e
		}
		if !st.IsDir() {
			return c.ErrUnsafe
		}
		s.dirs[name] = st
	}
	h, e := s.child.OpenFile("probe.img", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	defer func() {
		if h != nil {
			h.Close()
		}
	}()
	s.image, e = h.Stat()
	if e != nil {
		return e
	}
	if _, e = h.Write(body); e != nil {
		return e
	}
	if e = h.Sync(); e != nil {
		return e
	}
	e = h.Close()
	h = nil
	if e != nil {
		return e
	}
	return safefs.SyncDir(s.child)
}

// Rebind the exact three generated paths before planning a job.
func (s *Scratch) Bind(q *c.Request, write bool) error {
	for path, info := range map[string]os.FileInfo{"": s.created, "probe.img": s.image, "work": s.dirs["work"], "out": s.dirs["out"]} {
		_, a, e := bound.Clean(filepath.Join(s.where, path))
		if e != nil {
			return e
		}
		if info == nil || !os.SameFile(a, info) {
			return c.ErrIdentity
		}
	}
	q.Source = filepath.Join(s.where, "probe.img")
	q.Work = filepath.Join(s.where, "work")
	if write {
		q.Output = filepath.Join(s.where, "out")
	}
	return nil
}
func (s *Scratch) Register(p c.PlanSpec) error {
	if !job.ValidID(p.ID) || s.image == nil || p.Origin.Path != filepath.Join(s.where, "probe.img") {
		return c.ErrIdentity
	}
	fi, e := s.child.Lstat("probe.img")
	if e != nil || !fi.Mode().IsRegular() || !os.SameFile(s.image, fi) {
		return c.ErrIdentity
	}
	current, e := bound.Metadata(p.Origin.Path)
	if e != nil || p.Origin != current {
		return c.ErrIdentity
	}
	if p.WorkObject != bound.StableObject(s.dirs["work"]) || p.OutputObject != "" && p.OutputObject != bound.StableObject(s.dirs["out"]) {
		return c.ErrIdentity
	}
	s.jobs = append(s.jobs, job.Folder(p.ID))
	return nil
}
func (s *Scratch) Outputs(id string, rs []c.Receipt) {
	if !job.ValidID(id) {
		return
	}
	for _, x := range rs {
		if safefs.Name(x.File) {
			s.outputs[job.Folder(id)] = append(s.outputs[job.Folder(id)], x.File)
		}
	}
}
func (s *Scratch) Detach() error {
	if s.image == nil {
		return nil
	}
	now, e := s.child.Lstat("probe.img")
	if e != nil {
		return e
	}
	if !now.Mode().IsRegular() || !os.SameFile(s.image, now) {
		return c.ErrIdentity
	}
	if e = s.child.Remove("probe.img"); e != nil {
		return e
	}
	s.image = nil
	return nil
}

func cleanOne(r *os.Root, name string, files []string) error {
	d, e := bound.Subdir(r, name, false)
	if errors.Is(e, os.ErrNotExist) {
		return nil
	}
	if e != nil {
		return e
	}
	for _, f := range files {
		st, e := d.Lstat(f)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil || !st.Mode().IsRegular() || !safefs.Name(f) {
			d.Close()
			return c.ErrUnsafe
		}
		if e = d.Remove(f); e != nil {
			d.Close()
			return e
		}
	}
	st, e := d.Stat(".")
	d.Close()
	if e != nil {
		return e
	}
	return removeEmpty(r, name, st)
}
func removeEmpty(r *os.Root, name string, want os.FileInfo) error {
	cur, e := r.Lstat(name)
	if e != nil {
		return e
	}
	if !cur.IsDir() || !os.SameFile(cur, want) {
		return c.ErrIdentity
	}
	return r.Remove(name)
}
func (s *Scratch) cleanBranch(name string) error {
	if s.dirs[name] == nil {
		return nil
	}
	d, e := bound.Subdir(s.child, name, false)
	if e != nil {
		return e
	}
	cur, e := d.Stat(".")
	if e != nil || !os.SameFile(cur, s.dirs[name]) {
		d.Close()
		return c.ErrIdentity
	}
	for _, folder := range s.jobs {
		files := s.outputs[folder]
		if name == "work" {
			files = []string{"state.json", "job.lock"}
		}
		if e = cleanOne(d, folder, files); e != nil {
			d.Close()
			return e
		}
	}
	d.Close()
	return removeEmpty(s.child, name, cur)
}
func (s *Scratch) Close() error {
	defer s.parent.Close()
	cur, e := s.parent.Lstat(s.name)
	if e != nil || !cur.IsDir() || !os.SameFile(cur, s.created) {
		s.child.Close()
		return c.ErrIdentity
	}
	e = errors.Join(s.Detach(), s.cleanBranch("work"), s.cleanBranch("out"))
	s.child.Close()
	if e != nil {
		return e
	}
	return removeEmpty(s.parent, s.name, s.created)
}

// Name is a single generated component for a cleanup failure report.
func (s *Scratch) Name() string { return s.name }
