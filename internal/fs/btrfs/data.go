package btrfs

import (
	"context"
	"errors"
	"fmt"
	"sort"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Store runs of sector checksums, not one Go object per sector.
type checksums struct {
	f.Span
	raw []byte
}

func (d *disk) loadSums(ctx context.Context) error {
	r, ok := d.roots[7]
	if !ok {
		return bad
	}
	var table []checksums
	step := checksumSize(d.sum)
	if step == 0 {
		return unsupported
	}
	err := d.walk(ctx, 7, r.edge, func(k key, x item) error {
		if k.object != ^uint64(9) || k.typ != 128 || len(x.raw) == 0 || len(x.raw)%step != 0 {
			return bad
		}
		w := f.Span{Offset: int64(k.offset), Length: int64(len(x.raw)/step) * d.sector}
		if !w.Valid() || w.Offset%d.sector != 0 || len(table) > 0 && w.Offset < table[len(table)-1].End() {
			return bad
		}
		table = append(table, checksums{w, x.raw})
		return nil
	})
	if err == nil {
		d.sums = table
	}
	return err
}
func (d *disk) sectorSum(at int64) []byte {
	i := sort.Search(len(d.sums), func(i int) bool { return d.sums[i].End() > at })
	if i == len(d.sums) || at < d.sums[i].Offset || at%d.sector != 0 {
		return nil
	}
	step := checksumSize(d.sum)
	start := int((at-d.sums[i].Offset)/d.sector) * step
	return d.sums[i].raw[start : start+step]
}

type mapper struct {
	d *disk
	file
	runs                                  []f.Run
	checked, unchecked, degraded, invalid int
	replicas                              []f.Finding
}

func (m *mapper) add(r f.Run) error {
	n := len(m.runs)
	if !r.Span.Valid() || r.End() > m.n.size {
		return bad
	}
	if n > 0 {
		prev := &m.runs[n-1]
		if prev.End() != r.Offset {
			return bad
		}
		if r.Unit == nil && prev.Unit == nil && r.Member == prev.Member && r.State == prev.State && r.Reason == prev.Reason && (r.State != f.Data || prev.Physical+prev.Length == r.Physical) {
			prev.Length += r.Length
			return nil
		}
	} else if r.Offset != 0 {
		return bad
	}
	if n >= 32768 {
		return f.ErrBudget
	}
	m.runs = append(m.runs, r)
	return nil
}
func (m *mapper) put(w f.Span, state f.State, reason string) error {
	return m.add(f.Run{Span: w, State: state, Reason: reason})
}

func (m *mapper) reject(at int64, r f.Run, why string) {
	if len(m.replicas) >= 8 {
		return
	}
	pos := r.Reason
	if r.Member != "" {
		pos = fmt.Sprintf("%s at byte %d", r.Member, r.Physical)
	}
	m.replicas = append(m.replicas, f.Finding{Check: "Btrfs replica", Result: "rejected", Reason: fmt.Sprintf("logical sector at %d, %s, %s", at, pos, why)})
}

func (m *mapper) sector(ctx context.Context, at int64) (f.Run, error) {
	return m.readSector(ctx, at, nil)
}

func (m *mapper) readSector(ctx context.Context, at int64, dst []byte) (f.Run, error) {
	d := m.d
	if m.invalid+m.checked+m.unchecked >= 1<<20 {
		return f.Run{}, f.ErrBudget
	}
	if err := ctx.Err(); err != nil {
		return f.Run{}, err
	}
	if d.treeSector(at) {
		m.invalid++
		return f.Run{State: f.Missing, Reason: "reserved Btrfs tree page"}, nil
	}
	runs, err := d.locations(ctx, f.Span{Offset: at, Length: d.sector}, data)
	if err != nil {
		return f.Run{}, err
	}
	excludeSupers(runs)
	want := d.sectorSum(at)
	noSum := m.n.flags&1 != 0
	if want == nil && !noSum || want != nil && noSum {
		m.invalid++
		return f.Run{State: f.Missing, Reason: "missing or inconsistent Btrfs sector checksum"}, nil
	}
	var verify f.ReplicaCheck
	if !noSum {
		verify = func(_ context.Context, _ f.Run, raw []byte) (string, error) {
			if !matches(d.sum, want, raw) {
				return "checksum mismatch", nil
			}
			return "", nil
		}
	}
	pick, err := d.vol.ReadReplicas(ctx, f.Span{Offset: at, Length: d.sector}, runs, verify)
	if err != nil {
		return f.Run{}, err
	}
	for _, proof := range pick.Proofs {
		switch proof.Verdict {
		case f.ReplicaRejected, f.ReplicaUnavailable:
			m.reject(at, proof.Source, proof.Reason)
		default:
			if pick.Conflict {
				m.reject(at, proof.Source, "conflicting contents")
			}
		}
	}
	if pick.Conflict {
		m.invalid++
		return f.Run{State: f.Missing, Reason: "conflicting Btrfs data copies"}, nil
	}
	if pick.Usable == 0 {
		m.invalid++
		return f.Run{State: f.Missing, Reason: "no readable valid Btrfs sector copy"}, nil
	}
	if pick.Usable < len(runs) {
		m.degraded++
	}
	if noSum {
		m.unchecked++
	} else {
		m.checked++
	}
	if dst != nil {
		if int64(len(dst)) != d.sector || len(pick.Bytes) != len(dst) {
			return f.Run{}, bad
		}
		copy(dst, pick.Bytes)
	}
	return pick.Source, nil
}

func (m *mapper) mapExtent(ctx context.Context, x extent) (int64, error) {
	v := x.raw
	d := m.d
	size := m.n.size
	if len(v) < 21 || u64(v, 0) > m.root.gen || x.at < 0 || x.at%d.sector != 0 {
		return 0, bad
	}
	ram := int64(u64(v, 8))
	if ram < 0 {
		return 0, bad
	}
	encoded := v[16] != 0 || v[17] != 0 || u16(v, 18) != 0
	var codec string
	if v[17] == 0 && u16(v, 18) == 0 {
		switch v[16] {
		case 1:
			codec = "zlib"
		case 3:
			if d.features&zstdFeature != 0 {
				codec = "zstd"
			}
		}
	}
	lzo := v[16] == 2 && v[17] == 0 && u16(v, 18) == 0 && d.features&lzoFeature != 0
	if v[20] == 0 {
		if x.at != 0 || len(m.n.extents) != 1 || size <= 0 || size != ram || len(v) <= 21 {
			return 0, bad
		}
		w := f.Span{Length: size}
		if lzo {
			return size, m.lzoInline(w, x)
		}
		if codec != "" && size <= 128<<10 {
			// Kernel inline extents may contain a complete compressed
			// sector. mkfs may encode only the visible prefix.
			rounded := (size + d.sector - 1) / d.sector * d.sector
			unit := &f.Unit{Codec: codec, MaxWindow: windowLimit(codec), DecodedSize: rounded, MinDecoded: size, ZeroTail: true,
				Inputs: []f.EncodedRange{{Member: x.member, Physical: x.physical + 21, Length: int64(len(v) - 21)}}}
			return size, m.add(f.Run{Span: w, State: f.Decoded, Unit: unit})
		}
		if encoded {
			return size, m.put(w, f.Missing, "unsupported encoded inline Btrfs item")
		}
		if int64(len(v)-21) != size {
			return 0, bad
		}
		return size, m.add(f.Run{Span: w, Member: x.member, Physical: x.physical + 21, State: f.Data})
	}
	if len(v) != 53 || v[20] > 2 {
		return 0, bad
	}
	disk, length, shift, n := int64(u64(v, 21)), int64(u64(v, 29)), int64(u64(v, 37)), int64(u64(v, 45))
	logical := f.Span{Offset: x.at, Length: n}
	if !logical.Valid() || n%d.sector != 0 || disk < 0 || disk%d.sector != 0 || length < 0 || length%d.sector != 0 || shift < 0 || shift%d.sector != 0 {
		return 0, bad
	}
	if disk == 0 {
		if length != 0 || shift != 0 || encoded || v[20] != 1 {
			return 0, bad
		}
	} else {
		if _, e := f.Add(disk, length); e != nil || length == 0 || ram < n || shift > ram-n || !encoded && ram != length {
			return 0, bad
		}
	}
	if x.at >= size {
		return logical.End(), nil
	}
	w := f.Span{Offset: x.at, Length: min(size-x.at, n)}
	if lzo && v[20] == 1 {
		return logical.End(), m.lzoExtent(ctx, w, disk, length, ram, shift)
	}
	if codec != "" && v[20] == 1 {
		return logical.End(), m.compressed(ctx, w, disk, length, ram, shift, codec)
	}
	if encoded {
		return logical.End(), m.put(w, f.Missing, "unsupported encoded Btrfs extent")
	}
	if disk == 0 {
		return logical.End(), m.put(w, f.Zero, "explicit Btrfs hole")
	}
	if v[20] == 2 {
		return logical.End(), m.put(w, f.Zero, "unwritten Btrfs preallocation")
	}
	for off := int64(0); off < w.Length; off += d.sector {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		run, e := m.sector(ctx, disk+shift+off)
		if e != nil {
			return 0, e
		}
		run.Span = f.Span{Offset: x.at + off, Length: min(d.sector, w.Length-off)}
		if e = m.add(run); e != nil {
			return 0, e
		}
	}
	return logical.End(), nil
}

func (m *mapper) gap(a, z int64) error {
	if a >= z {
		return nil
	}
	w := f.Span{Offset: a, Length: z - a}
	if m.d.features&0x200 == 0 {
		return m.put(w, f.Missing, "extent record absent without NO_HOLES")
	}
	return m.put(w, f.Zero, "implicit hole in complete NO_HOLES tree")
}
func (m *mapper) mapFile(ctx context.Context) error {
	pos := int64(0)
	var recorded int64
	for _, x := range m.n.extents {
		if x.at < pos {
			return bad
		}
		if err := m.gap(pos, min(m.n.size, x.at)); err != nil {
			return err
		}
		end, err := m.mapExtent(ctx, x)
		if err != nil {
			return err
		}
		if x.raw[20] == 0 || u64(x.raw, 21) != 0 {
			recorded += end - x.at
		}
		pos = end
	}
	// Removing an extent from an otherwise parseable leaf must not turn
	// initialized data into a plausible NO_HOLES sparse range.
	if recorded != m.n.allocated {
		return bad
	}
	return m.gap(pos, m.n.size)
}

func (d *disk) object(ctx context.Context, x file) (f.Object, error) {
	n := x.n
	o := f.Object{Size: n.size, Status: f.Live, Links: n.links, Key: f.Key{Volume: d.id.String(),
		Tree: number(x.tree), Object: number(n.id), Generation: number(n.gen),
		Snapshot: fmt.Sprintf("tree-%d-transid-%d", x.tree, x.root.gen)}}
	o.Evidence = []f.Finding{{Check: "Btrfs committed root", Result: "selected", Reason: fmt.Sprintf(
		"super generation %d, tree %d generation %d root key %d, UUID %s, parent UUID %s, read-only %v", d.gen, x.tree, x.root.gen, x.root.rootKey, x.root.id, x.root.parent, x.root.readonly)}}
	m := mapper{d: d, file: x}
	if e := m.mapFile(ctx); e != nil {
		if !errors.Is(e, bad) {
			return f.Object{}, e
		}
		o.Unresolved = "invalid Btrfs file extent layout"
		if n.size != 0 {
			o.Runs = []f.Run{{Span: f.Span{Length: n.size}, State: f.Missing, Reason: o.Unresolved}}
		}
		return o, nil
	}
	o.Runs = m.runs
	o.Evidence = append(o.Evidence, m.replicas...)
	if m.checked+m.unchecked+m.invalid > 0 {
		result := "passed"
		if m.unchecked > 0 {
			result = "no-data-checksum"
		}
		if m.invalid > 0 {
			result = "incomplete"
		}
		o.Evidence = append(o.Evidence, f.Finding{Check: "Btrfs data sectors", Result: result, Reason: fmt.Sprintf(
			"verified %d, unchecked %d, redundant copy unavailable or rejected %d, withheld %d", m.checked, m.unchecked, m.degraded, m.invalid)})
	}
	return o, nil
}

const zstdFeature = 1 << 4

// The Btrfs Zstandard window is limited to 128 KiB even for streams
// without a declared content size. See Linux fs/btrfs/zstd.c.
func windowLimit(codec string) int64 {
	if codec == "zstd" {
		return 128 << 10
	}
	return 0
}

// Each stored sector must be verified before decoding. An uncompressed
// extent offset is never a physical offset into a compressed stream.
func (m *mapper) compressed(ctx context.Context, w f.Span, disk, length, ram, shift int64, codec string) error {
	const maxBlock = 128 << 10
	sector := m.d.sector
	if ram > maxBlock || length > maxBlock || ram%sector != 0 {
		return m.put(w, f.Missing, "invalid Btrfs "+codec+" unit size")
	}
	// mkfs.btrfs -r can round ram_bytes up to the next sector even
	// when the stream ends exactly at EOF. Never invent the tail.
	u := &f.Unit{Codec: codec, MaxWindow: windowLimit(codec), DecodedSize: ram, Skip: shift, Align: sector}
	if minimum := max(shift+w.Length, ram-sector+1); minimum < ram {
		u.MinDecoded = minimum
	}
	for i := int64(0); i < length; i += sector {
		if err := ctx.Err(); err != nil {
			return err
		}
		r, err := m.sector(ctx, disk+i)
		if err != nil {
			return err
		}
		if r.State != f.Data {
			return m.put(w, f.Missing, fmt.Sprintf("Btrfs %s input sector %d: %s", codec, disk+i, r.Reason))
		}
		if n := len(u.Inputs); n > 0 {
			last := &u.Inputs[n-1]
			if r.Member == last.Member && r.Physical == last.Physical+last.Length {
				last.Length += sector
				continue
			}
		}
		u.Inputs = append(u.Inputs, f.EncodedRange{Member: r.Member, Physical: r.Physical, Length: sector})
	}
	return m.add(f.Run{Span: w, State: f.Decoded, Unit: u})
}
