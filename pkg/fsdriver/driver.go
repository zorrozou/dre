// Package fsdriver is the extension boundary for read-only filesystem modules.
// Drivers receive authorized byte views, never the output root or job store.
package fsdriver

import (
	"context"
	"io"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

type (
	Spec           = c.DriverSpec
	Probe          = c.Probe
	Object         = c.Object
	Key            = c.FileKey
	Link           = c.Link
	NameChange     = c.NameChange
	Run            = c.Run
	Unit           = c.Unit
	EncodedRange   = c.EncodedRange
	Decoding       = c.Decoding
	Extent         = c.Extent
	Finding        = c.Finding
	Span           = c.Span
	State          = c.State
	View           = content.View
	Descriptor     = c.ViewDescriptor
	Piece          = content.Piece
	Derivation     = c.Derivation
	StripePosition = c.StripePosition
	Mapping        = c.Mapping
	Contribution   = c.Contribution
)

const (
	Data        = c.Data
	Rebuilt     = c.Rebuilt
	Decoded     = c.Decoded
	Zero        = c.Zero
	Missing     = c.Missing
	Unreadable  = c.Unreadable
	Inferred    = c.Inferred
	AssumedZero = c.AssumedZero
	Deleted     = "deleted"
	Live        = "live"
	Historical  = "historical"
	Hidden      = "hidden"
	Visible     = "visible"
	Unknown     = "unknown"
	// Historical name observations. None grant directory access.
	AliasRemoved   = "removed_while_linked"
	NameReassigned = "reassigned"
	LastUnlink     = "last_unlink"
)

var (
	ErrRange   = c.ErrRange
	ErrCorrupt = c.ErrCorrupt
	ErrBudget  = c.ErrBudget
	ErrGap     = content.ErrGap
)

// Driver methods must be deterministic and cancellation-aware. A driver is
// shared between jobs. Open creates private per-job caches, also on resume.
type Driver interface {
	Spec() Spec
	Probe(context.Context, Volume) (Probe, error)
	Open(context.Context, Volume, Probe) (Scanner, error)
}

// Slot describes the planned topology. It exposes neither paths nor readers.
type Slot struct {
	ID, Role string
	Size     int64
	Missing  bool
}

// MultiDevice is optional. The engine requires explicit acceptance of the
// member roles before a job can be authorized. Probe must still establish
// the real on-disk identities, transaction compatibility and geometry.
type MultiDevice interface {
	Driver
	ValidateMembers([]Slot) error
}

// Locator optionally identifies volume starts without a partition table. The
// anchor is relative to the volume origin. Locate receives the bounded suffix
// at a possible origin. Return length zero for a false hit. The engine probes
// the exact slice again before recording a location. It never calls Open here.
type Locator interface {
	Anchor() (pattern []byte, offset int64)
	Locate(context.Context, Volume) (int64, error)
}

// LocatingDriver combines the optional location capability with the
// driver's exact-slice Probe. Locator remains usable on its own.
type LocatingDriver interface {
	Driver
	Locator
}

// Scanner.Next must accept its last committed cursor after a fresh Open.
// A non-final batch must strictly advance Next, even when no objects matched.
type Scanner interface {
	Next(ctx context.Context, cursor uint64, limit int) (Batch, error)
}
type ScanFunc func(context.Context, uint64, int) (Batch, error)

func (f ScanFunc) Next(ctx context.Context, cursor uint64, limit int) (Batch, error) {
	return f(ctx, cursor, limit)
}

type Batch struct {
	Replay  *ReplayWindow `json:"replay,omitempty"`
	Objects []Object
	Issues  []Finding
	Next    uint64
	Done    bool
}

// Member.Size is the logical size of the authorized zero-based view.
// A nil View represents an explicitly missing member of known size.
type Member struct {
	ID, Role, Version string
	Size              int64
	View              View
}
type Volume struct {
	id, version string
	members     []Member
	byID        map[string]int
}

func NewVolume(id, version string, members []Member) (Volume, error) {
	if id == "" || version == "" || len(members) == 0 || len(members) > 4096 {
		return Volume{}, ErrRange
	}
	v := Volume{id: id, version: version, members: slices.Clone(members), byID: make(map[string]int)}
	for i, m := range v.members {
		if m.ID == "" || m.Role == "" || m.Size <= 0 || m.Version == "" {
			return Volume{}, ErrRange
		}
		if _, ok := v.byID[m.ID]; ok {
			return Volume{}, ErrCorrupt
		}
		if m.View != nil && m.View.Descriptor().Read != (Span{Length: m.Size}) {
			return Volume{}, ErrRange
		}
		v.byID[m.ID] = i
	}
	return v, nil
}
func (v Volume) ID() string        { return v.id }
func (v Volume) Version() string   { return v.version }
func (v Volume) Members() []Member { return slices.Clone(v.members) }
func (v Volume) Member(id string) (Member, bool) {
	i, ok := v.byID[id]
	if !ok {
		return Member{}, false
	}
	return v.members[i], true
}

// Single returns the sole readable member. Multi-device formats must bind
// members explicitly by verified identity instead of relying on array order.
func (v Volume) Single() (Member, error) {
	if len(v.members) != 1 {
		return Member{}, ErrRange
	}
	if v.members[0].View == nil {
		return Member{}, ErrGap
	}
	return v.members[0], nil
}

// ReaderView is for independent harnesses. Engine jobs supply their own
// range-limited views and share one read budget with the recovery pipeline.
func ReaderView(id, version string, r io.ReaderAt, size int64, gaps []Span) (View, error) {
	return content.NewSource(r, id, Descriptor{ID: id, Kind: "reader", Version: version, Read: Span{Length: size}}, gaps, 64<<10, 0)
}
func Exact(ctx context.Context, v View, off, n int64) ([]byte, bool, error) {
	if v == nil {
		return nil, false, ErrRange
	}
	return content.Exact(ctx, v, off, n)
}

// Block returns the absolute byte span of count blocks, rejecting wrapped
// multiplication and any reference beyond the supplied view.
func Block(bound Span, index, count uint64, unit int64) (Span, error) {
	if !bound.Valid() || count == 0 || unit <= 0 {
		return Span{}, ErrRange
	}
	available := uint64(bound.Length / unit)
	if index > available || count > available-index {
		return Span{}, ErrRange
	}
	return Span{Offset: bound.Offset + int64(index)*unit, Length: int64(count) * unit}, nil
}

// Slice creates a zero-based logical view without exposing a parent handle.
func Slice(parent View, id string, w Span) (View, error) {
	if parent == nil || !parent.Descriptor().Read.Contains(w) {
		return nil, ErrRange
	}
	d := Descriptor{ID: id, Kind: "slice", Version: parent.Descriptor().Version, Read: Span{Length: w.Length}}
	return content.NewMapped(d, []content.Segment{{Logical: d.Read, Parent: parent, Physical: w.Offset, State: Data}})
}

// Map validates complete logical coverage and member bounds before any read.
// Zero-length files have no view and no runs. They are handled at object level.
func (v Volume) Map(id string, size int64, runs []Run) (View, error) {
	return v.mapRuns(id, size, runs, false, DefaultExpansion)
}

// MapObject keeps historical file extents separate from current device
// fallbacks. A sparse run established by this file's own metadata is still
// an explicit zero. A currently unmapped storage block is not.
func (v Volume) MapObject(id string, obj Object) (View, error) {
	return v.MapObjectLimit(id, obj, DefaultExpansion)
}

// MapObjectLimit charges every decoded unit at its full original size,
// even if a clone or snapshot only references a short slice of its output.
func (v Volume) MapObjectLimit(id string, obj Object, maxExpanded int64) (View, error) {
	if obj.Status != Live && obj.Status != Deleted && obj.Status != Historical {
		return nil, ErrCorrupt
	}
	return v.mapRuns(id, obj.Size, obj.Runs, obj.Status != Live, maxExpanded)
}

func (v Volume) mapRuns(id string, size int64, runs []Run, historical bool, maxExpanded int64) (View, error) {
	if id == "" || size <= 0 || len(runs) == 0 || len(runs) > 32768 {
		return nil, ErrRange
	}
	segs := make([]content.Segment, 0, len(runs))
	for _, r := range runs {
		s := content.Segment{Logical: r.Span, Physical: r.Physical, State: r.State, Reason: r.Reason}
		if r.State != Decoded && r.Unit != nil {
			return nil, ErrCorrupt
		}
		switch r.State {
		case Decoded:
			if r.Unit == nil || r.Member != "" || r.Physical != 0 || r.Unit.DecodedSize < 1 || r.Unit.Skip < 0 || !r.Span.Valid() || r.Unit.Skip > r.Unit.DecodedSize-r.Length {
				return nil, ErrCorrupt
			}
			if m := r.Unit.MinDecoded; m != 0 && (m < r.Unit.Skip+r.Length || m > r.Unit.DecodedSize) {
				return nil, ErrCorrupt
			}
			if r.Unit.DecodedSize > maxExpanded {
				return nil, ErrBudget
			}
			maxExpanded -= r.Unit.DecodedSize
			view, e := v.unit(id, *r.Unit, historical)
			if e != nil {
				return nil, e
			}
			s.Parent = view
			s.Physical = r.Unit.Skip
			s.State = Data
		case Data, Inferred:
			m, ok := v.Member(r.Member)
			if !ok || !(Span{Length: m.Size}).Contains(Span{Offset: r.Physical, Length: r.Length}) {
				return nil, ErrRange
			}
			if m.View == nil {
				s.State = Missing
				s.Reason = "missing member " + r.Member
				s.Physical = 0
			} else {
				s.Parent = m.View
				s.Historical = historical
			}
		case Zero, Missing, Unreadable, AssumedZero:
			if r.Member != "" || r.Physical != 0 || r.Reason == "" {
				return nil, ErrCorrupt
			}
		default:
			return nil, ErrCorrupt
		}
		segs = append(segs, s)
	}
	return content.NewMapped(Descriptor{ID: id, Kind: "file", Version: v.version, Read: Span{Length: size}}, segs)
}

// WalkGuard limits revisits along a driver-defined chain or tree path.
// Use a separate guard for each independent root or version.
type WalkGuard struct {
	seen      map[uint64]struct{}
	remaining int
}

func NewWalkGuard(maxNodes int) *WalkGuard { return &WalkGuard{make(map[uint64]struct{}), maxNodes} }
func (g *WalkGuard) Visit(id uint64) error {
	if _, ok := g.seen[id]; ok {
		return ErrCorrupt
	}
	if g.remaining <= 0 {
		return ErrBudget
	}
	g.remaining--
	g.seen[id] = struct{}{}
	return nil
}

// Add checks an offset plus a non-negative length without a wrapping sum.
func Add(off, n int64) (int64, error) {
	if off < 0 || n < 0 || off > math.MaxInt64-n {
		return 0, ErrRange
	}
	return off + n, nil
}

func ValidText(s string, limit int) bool {
	return len(s) <= limit && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}
