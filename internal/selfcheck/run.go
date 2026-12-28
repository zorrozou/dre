// Package selfcheck exercises the built-in engine with small, synthetic,
// in-memory inputs. It has no file, process, network or plugin inputs.
package selfcheck

import (
	"bytes"
	"context"
	"errors"
	"strings"

	"github.com/zorrozou/dre/internal/carve"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// These are minima, independent of the registration code. A build that
// silently omits a supported driver must not certify its own subset.
const requiredFS = "btrfs cramfs erofs exfat ext4 f2fs fat hfsplus iso9660 jffs2 ntfs overlay romfs squashfs udf xfs"
const requiredRaw = "lucene gzip zlib bzip2 xz lzma zstd lzop lz4 cpio 7z rar ar tar tiff bmp webp mkv mp4 rpm pgheap pgwal innodb translog translog-hint binlog mp3 flv ogg wav sqlite iso jpeg png gif zip pdf elf pe class macho text"

type Report struct {
	Schema      int     `json:"schema"`
	Algorithm   string  `json:"algorithm"`
	Mode        string  `json:"mode"`
	Passed      bool    `json:"passed"`
	Filesystems int     `json:"filesystems"`
	Carvers     int     `json:"carvers"`
	Checks      []Check `json:"checks"`
}
type Check struct {
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
	Count  int    `json:"count,omitempty"`
	Driver string `json:"driver,omitempty"`
}

func (r *Report) record(name string, n int, d string, err error) error {
	r.Checks = append(r.Checks, Check{Name: name, Count: n, Driver: d, Passed: err == nil})
	return err
}

func registry(reg driver.Registry) ([]driver.Driver, []driver.Filesystem, error) {
	names := reg.Names()
	raw, fs, e := reg.Resolve(names)
	if e != nil {
		return nil, nil, e
	}
	seen := map[string]string{}
	for _, d := range raw {
		if d.Name == "" || seen[d.Name] != "" || d.Blocks == nil && d.Check == nil && d.Prepare == nil {
			return nil, nil, c.ErrCorrupt
		}
		seen[d.Name] = "raw"
	}
	for _, d := range fs {
		if d.Spec.Name == "" || d.Spec.Version == "" || seen[d.Spec.Name] != "" {
			return nil, nil, c.ErrCorrupt
		}
		seen[d.Spec.Name] = "fs"
	}
	for _, n := range strings.Fields(requiredRaw) {
		if seen[n] != "raw" {
			return nil, nil, c.ErrCorrupt
		}
	}
	for _, n := range strings.Fields(requiredFS) {
		if seen[n] != "fs" {
			return nil, nil, c.ErrCorrupt
		}
	}
	return raw, fs, nil
}

// Run is for the built-in registry only. Callers must not pass third-party
// drivers. Counts on a failed check include only completed cases.
func Run(ctx context.Context, reg driver.Registry) (Report, error) {
	r := Report{Schema: 1, Algorithm: c.Algorithm, Mode: "memory", Checks: []Check{}}
	if e := ctx.Err(); e != nil {
		return r, e
	}
	raw, fs, e := registry(reg)
	r.Carvers, r.Filesystems = len(raw), len(fs)
	if r.record("registry", len(raw)+len(fs), "", e) != nil {
		return r, e
	}
	v, e := source(make([]byte, 64<<10), 4096, nil)
	if e != nil {
		return r, r.record("blank", 0, "", e)
	}
	n, d, e := blankFS(ctx, fs, v)
	if r.record("filesystem_negative", n, d, e) != nil {
		return r, e
	}
	m, e := carve.Batch(ctx, v, v.Descriptor().Read, 256, raw...)
	if e == nil && (m.Count() != 0 || len(m.Groups) != len(raw)) {
		e = c.ErrCorrupt
	}
	if e != nil {
		return r, r.record("carver_negative", 0, "", e)
	}
	r.record("carver_negative", len(raw), "", nil)
	for _, step := range []struct {
		name string
		run  func(context.Context, driver.Registry) (int, string, error)
	}{
		{"romfs", romfs},
		{"records", records},
		{"custom_rule", custom},
		{"read_scope", limits},
	} {
		if e = ctx.Err(); e != nil {
			return r, e
		}
		n, d, e = step.run(ctx, reg)
		if r.record(step.name, n, d, e) != nil {
			return r, e
		}
	}
	if e = ctx.Err(); e != nil {
		return r, e
	}
	r.Passed = true
	return r, nil
}
func source(body []byte, chunk int64, gaps []c.Span) (*content.Source, error) {
	return content.NewSource(bytes.NewReader(body), "data", c.ViewDescriptor{ID: "selftest", Kind: "reader", Version: "1", Read: c.Span{Length: int64(len(body))}}, gaps, chunk, 8<<20)
}
func volume(v content.View, overlay bool) (f.Volume, error) {
	list := []f.Member{{ID: "data", Role: "data", Size: v.Descriptor().Read.Length, Version: "1", View: v}}
	if overlay {
		m := list[0]
		m.ID = "layer"
		m.Role = "oci-tar"
		list = append(list, m)
	}
	return f.NewVolume("selftest", "1", list)
}
func blankFS(ctx context.Context, systems []driver.Filesystem, v content.View) (int, string, error) {
	for i, d := range systems {
		if e := ctx.Err(); e != nil {
			return i, d.Spec.Name, e
		}
		overlay := d.Spec.Name == "overlay"
		vol, e := volume(v, overlay)
		if e != nil {
			return i, d.Spec.Name, e
		}
		p, e := d.Driver.Probe(ctx, vol)
		// OverlayFS explicitly requires a structured manifest, not just a disk.
		if overlay && errors.Is(e, c.ErrCorrupt) && !p.Matched {
			continue
		}
		if e != nil {
			return i, d.Spec.Name, e
		}
		if p.Matched || overlay {
			return i, d.Spec.Name, c.ErrCorrupt
		}
	}
	return len(systems), "", nil
}
