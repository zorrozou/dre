// Package export is the only package that writes user deliverables.
package export

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/zorrozou/dre/internal/catalog"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/job"
	"github.com/zorrozou/dre/internal/safefs"
	"github.com/zorrozou/dre/internal/source"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"io"
	"os"
	"slices"
	"strings"
)

type Part struct {
	CheckPayload    bool
	Payload         int64
	LimitedFrom     int64
	View            content.View
	ID, Name        string
	Source, Logical c.Span
	Expected        string
	AssumedZero     int64
}

func Parts(p c.PlanSpec, x c.Candidate, v content.View) ([]Part, error) {
	if !catalog.ValidPrefix(p.Request.CarveFilter, &x) {
		return nil, c.ErrGrant
	}
	if p.Request.ListOnly || x.SelectionExcluded || !p.Request.Selects(x) {
		return nil, c.ErrGrant
	}
	if !catalog.Eligible(p.Request.CarveFilter, &x) {
		return nil, c.ErrGrant
	}
	if filter := p.Request.CarveFilter; filter != nil && (x.File != nil || !filter.Allows(p.View.Read, x.Region)) {
		return nil, c.ErrGrant
	}
	if x.Disposition == "withheld" {
		return nil, nil
	}
	if x.File == nil && p.Request.FreeCarvesOnly && (x.CarveSpace == nil || x.CarveSpace.State != "free" || x.CarveSpace.Blocker != (c.Span{})) {
		return nil, c.ErrGrant
	}
	if len(p.Request.MatchSHA256) > 0 {
		if _, ok := slices.BinarySearch(p.Request.MatchSHA256, x.CheckedSHA256); !ok || !job.ValidID(x.CheckedSHA256) || x.Disposition == "fragments" {
			return nil, c.ErrGrant
		}
	} else if x.CheckedSHA256 != "" {
		return nil, c.ErrCorrupt
	}
	if x.ViewID != p.View.ID || !safefs.Name(x.ID) {
		return nil, c.ErrGrant
	}
	var base int64
	if x.File != nil {
		obj := x.File
		if obj.RequirePartial && (obj.Status != f.Historical || obj.Size <= 0 || obj.RequireDigest || obj.Fragment != nil || len(obj.Links) != 0 || x.Disposition != "fragments" || x.Grade != "partial" || catalog.HasAssumedZero(*obj)) {
			return nil, c.ErrGrant
		}
		if obj.Fragment != nil {
			if f.ValidateFragment(*obj) != nil || x.Grade != "partial" || x.Disposition != "fragments" || x.Region.Length != obj.Fragment.Length {
				return nil, c.ErrGrant
			}
			base = obj.Fragment.Offset
		}
		if !catalog.Allowed(p.Request, *obj) || catalog.FileID(x.Driver, obj.Key) != x.ID || x.Region.Offset != 0 || obj.Size < 0 || x.Region.Length != obj.Size {
			return nil, c.ErrGrant
		}
		allowed := false
		for _, spec := range p.Filesystems {
			if spec.Name == x.Driver {
				allowed = true
			}
		}
		if !allowed {
			return nil, c.ErrGrant
		}
		if obj.Size > 0 {
			vol, e := catalog.Volume(v)
			if e != nil {
				return nil, e
			}
			v, e = vol.MapObjectLimit(x.ID, *obj, p.Request.MaxExpanded)
			if e != nil {
				return nil, e
			}
		} else if len(obj.Runs) != 0 {
			return nil, c.ErrCorrupt
		}
		var err error
		v, err = checkUnits(v, x)
		if err != nil {
			return nil, err
		}
		if catalog.HasAssumedZero(*obj) || x.Grade == "hypothesis" || x.AssumedZero != 0 || x.HypothesisSHA256 != "" {
			if x.Disposition != "hypothesis" || !catalog.ValidHypothesis(p.Request, x) {
				return nil, c.ErrGrant
			}
			return []Part{{View: content.ZeroHypothesis{View: v}, ID: x.ID, Name: x.ID + ".hypothesis.bin", Source: x.Region, Logical: x.Region, Expected: x.HypothesisSHA256, AssumedZero: x.AssumedZero}}, nil
		}
		if x.Disposition == "mapped" && x.Grade == "mapped" && x.Readable == obj.Size {
			return []Part{{View: v, ID: x.ID, Name: catalog.WholeName(p.Request, &x), Source: x.Region, Logical: x.Region, Expected: x.CheckedSHA256}}, nil
		}
	} else if p.Request.Directory != "" || !p.View.Read.Contains(x.Region) {
		return nil, c.ErrGrant
	}
	if x.File == nil && strings.HasPrefix(x.Driver, "custom-") {
		if !slices.Contains(p.Request.Drivers, x.Driver) || x.Grade != "partial" || x.Disposition != "fragments" || x.Driver != x.Codec ||
			x.Region.Length > p.Request.MaxRecord || !slices.ContainsFunc(p.Request.Rules, func(r c.FileRule) bool {
			return x.Driver == "custom-"+r.Name && (r.Fixed > 0 && x.Region.Length == r.Fixed || r.Fixed == 0 && x.Region.Length >= r.Min && x.Region.Length <= r.Max)
		}) {
			return nil, c.ErrGrant
		}
	}
	text := x.File == nil && x.Driver == "text"
	if text && (!slices.Contains(p.Request.Drivers, "text") || x.Disposition != "fragments" ||
		x.Readable != x.Region.Length || x.Region.Length > p.Request.MaxRecord) {
		return nil, c.ErrGrant
	}
	if x.Disposition == "complete" && x.CarvedWhole() {
		return []Part{{View: v, ID: x.ID, Name: x.ID + ".bin", Source: x.Region, Logical: c.Span{Length: x.Region.Length}, Expected: x.CheckedSHA256}}, nil
	}
	if x.Disposition != "fragments" || !p.Request.AllowPartial || x.Grade != "partial" {
		return nil, c.ErrGrant
	}
	spans, err := catalog.FragmentRanges(&x, base, p.Request.JoinFragments)
	if err != nil {
		return nil, err
	}
	var parts []Part
	for _, logical := range spans {
		source := c.Span{Offset: x.Region.Offset + (logical.Offset - base), Length: logical.Length}
		parts = append(parts, Part{View: v, ID: x.ID, Name: fmt.Sprintf("%s.at-%016x.part", x.ID, logical.Offset), Source: source, Logical: logical})
	}
	return parts, nil
}

// Discard releases an interrupted, never-published stage. A name alone
// cannot establish ownership. Never truncate an existing file or follow a link.
func Discard(dir *os.Root, part Part, st job.Stage) error {
	if !safefs.Name(st.Temp) || !strings.HasPrefix(st.Temp, ".dre-") || !strings.HasSuffix(st.Temp, ".tmp") || st.File != part.Name || st.Candidate != part.ID || st.Object == "" {
		return c.ErrCorrupt
	}
	info, err := dir.Lstat(st.Temp)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || source.StableObject(info) != st.Object || info.Size() > part.Logical.Length {
		return c.ErrConflict
	}
	if err = dir.Remove(st.Temp); err != nil {
		return err
	}
	return safefs.SyncDir(dir)
}

func Stage(ctx context.Context, dir *os.Root, v content.View, part Part, reserve func(job.Stage) error, started func() error) (*job.Pending, error) {
	if err := safefs.Absent(dir, part.Name); err != nil {
		return nil, err
	}
	f, tmp, err := safefs.Temp(dir)
	if err != nil {
		return nil, err
	}
	info, e := f.Stat()
	if e != nil {
		f.Close()
		return nil, e
	}
	st := job.Stage{Temp: tmp, Object: source.StableObject(info), Candidate: part.ID, File: part.Name}
	keep := false
	defer func() {
		if !keep {
			f.Close()
			_ = Discard(dir, part, st)
		}
	}()
	if err = safefs.SyncDir(dir); err != nil {
		return nil, err
	}
	if err = reserve(st); err != nil {
		return nil, err
	}
	h := sha256.New()
	out := io.MultiWriter(f, h)
	var written, charged int64
	if part.CheckPayload && (part.Payload < 0 || part.Payload > part.Logical.Length) {
		return nil, c.ErrCorrupt
	}
	var lastHole bool
	if part.Source.Length > 0 {
		err = v.Read(ctx, part.Source, func(p content.Piece) error {
			if (p.State != c.Data && p.State != c.Zero && !content.Reconstructed(p.Extent) && !content.Decoded(p.Extent)) || int64(len(p.Bytes)) != p.Length {
				return c.ErrIdentity
			}
			// The temporary file is new. Preserve explicitly mapped zero
			// runs as sparse holes when the destination supports them.
			// Hash and count the full logical length, including the tail.
			// Only data writes consume the optional payload quota.
			var n int
			var e error
			lastHole = p.State == c.Zero
			if lastHole {
				for _, b := range p.Bytes {
					if b != 0 {
						return c.ErrIdentity
					}
				}
				at, err := f.Seek(p.Length, io.SeekCurrent)
				if err != nil {
					return err
				}
				if at != written+p.Length {
					return c.ErrIdentity
				}
				n, e = h.Write(p.Bytes)
			} else {
				// Enforce the plan again on the actual pieces before any data write.
				if part.CheckPayload && p.Length > part.Payload-charged {
					return c.ErrIdentity
				}
				n, e = out.Write(p.Bytes)
				charged += int64(n)
			}
			if e == nil && written == 0 {
				e = started()
			}
			written += int64(n)
			return e
		})
	}
	if err != nil {
		return nil, err
	}
	if part.CheckPayload && charged != part.Payload {
		return nil, c.ErrIdentity
	}
	if written != part.Logical.Length {
		return nil, io.ErrShortWrite
	}
	if lastHole {
		if err = f.Truncate(written); err != nil {
			return nil, err
		}
	}
	if err = f.Sync(); err != nil {
		return nil, err
	}
	if err = f.Close(); err != nil {
		return nil, err
	}
	if err = safefs.SyncDir(dir); err != nil {
		return nil, err
	}
	now, err := dir.Lstat(tmp)
	if err != nil || !os.SameFile(info, now) || !now.Mode().IsRegular() {
		return nil, c.ErrConflict
	}
	r := c.Receipt{LimitedFrom: part.LimitedFrom, AssumedZero: part.AssumedZero, CandidateID: part.ID, File: part.Name, Logical: part.Logical, SHA256: hex.EncodeToString(h.Sum(nil))}
	if part.Expected != "" && part.Expected != r.SHA256 {
		return nil, c.ErrIdentity
	}
	keep = true
	return &job.Pending{Temp: tmp, Object: st.Object, Receipt: r}, nil
}

func Verify(ctx context.Context, dir *os.Root, name string, r c.Receipt) error {
	f, err := safefs.OpenRegular(dir, name)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if (r.Logical != (c.Span{}) && !r.Logical.Valid()) || info.Size() != r.Logical.Length {
		return c.ErrConflict
	}
	h := sha256.New()
	buf := make([]byte, 128<<10)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := f.Read(buf)
		if n > 0 {
			h.Write(buf[:n])
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
	}
	if hex.EncodeToString(h.Sum(nil)) != r.SHA256 {
		return c.ErrConflict
	}
	check, err := dir.Lstat(name)
	if err != nil || !os.SameFile(info, check) || !info.Mode().IsRegular() {
		return c.ErrConflict
	}
	return nil
}

// Publish is recoverable only when a durable intent already exists. An existing
// destination is considered ours only if it is the same regular file as the stage.
func Publish(ctx context.Context, dir *os.Root, p *job.Pending) error {
	if !safefs.Name(p.Temp) || !strings.HasPrefix(p.Temp, ".dre-") || !strings.HasSuffix(p.Temp, ".tmp") || !safefs.OutputName(p.Receipt.File) {
		return c.ErrUnsafe
	}
	original, err := dir.Lstat(p.Temp)
	if err != nil {
		return err
	}
	if !original.Mode().IsRegular() || source.StableObject(original) != p.Object {
		return c.ErrConflict
	}
	if err := Verify(ctx, dir, p.Temp, p.Receipt); err != nil {
		return err
	}
	if err := dir.Link(p.Temp, p.Receipt.File); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	a, e := dir.Lstat(p.Temp)
	if e != nil {
		return e
	}
	b, e := dir.Lstat(p.Receipt.File)
	if e != nil {
		return e
	}
	if !a.Mode().IsRegular() || !b.Mode().IsRegular() || !os.SameFile(a, b) || !os.SameFile(original, a) {
		return c.ErrConflict
	}
	return safefs.SyncDir(dir)
}
