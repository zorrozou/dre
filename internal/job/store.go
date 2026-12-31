// Package job persists bounded single-writer checkpoints. The digest catches
// truncation and accidental edits. It is not authentication of a hostile job store.
package job

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/zorrozou/dre/internal/carve"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/policy"
	"github.com/zorrozou/dre/internal/safefs"
	"github.com/zorrozou/dre/internal/source"
	"io"
	"os"
	"strings"
)

const MaxState = c.DefaultCheckpointBytes

// ErrCheckpointSize is distinct from the per-job read and item budgets.
var ErrCheckpointSize = fmt.Errorf("%w: checkpoint size", c.ErrBudget)

const stateName = "state.json"

type Pending struct {
	Object  string    `json:"object"`
	Temp    string    `json:"temp"`
	Receipt c.Receipt `json:"receipt"`
}
type Stage struct {
	Temp      string `json:"temp"`
	Object    string `json:"object"`
	Candidate string `json:"candidate"`
	File      string `json:"file"`
}
type State struct {
	Batch        *Batch        `json:"export_batch,omitempty"`
	TrimSeal     string        `json:"trim_seal,omitempty"`
	TrimCount    int           `json:"trim_count,omitempty"`
	StreamCursor int           `json:"stream_cursor,omitempty"`
	Staging      *Stage        `json:"staging,omitempty"`
	Cleanup      string        `json:"cleanup,omitempty"`
	Plan         c.PlanSpec    `json:"plan"`
	Digest       string        `json:"source_digest"`
	Phase        string        `json:"phase"`
	Cursor       int64         `json:"cursor"`
	Markers      carve.Markers `json:"markers"`
	Checked      int           `json:"checked"`
	Pending      *Pending      `json:"pending,omitempty"`
	Report       c.Report      `json:"report"`

	// ReusedMarkerDigest binds the copied marker set to its source index.
	ReusedMarkerDigest string `json:"reused_marker_digest,omitempty"`
	DiscoveryScope     string `json:"discovery_scope,omitempty"`
	RegionHashes       []byte `json:"region_hashes,omitempty"`
	RefreshMask        []byte `json:"refresh_mask,omitempty"`
}
type Store struct {
	root *os.Root
	lock *os.File
}

func ValidID(id string) bool {
	if len(id) != 64 || id != strings.ToLower(id) {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}
func Folder(id string) string { return "job-" + id }

func Open(work, object, id string, write, create bool) (*Store, error) {
	if !ValidID(id) {
		return nil, c.ErrUnsafe
	}
	parent, err := source.OpenRoot(work, object)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	r, err := source.Subdir(parent, Folder(id), create)
	if err != nil {
		return nil, err
	}
	s := &Store{root: r}
	if write {
		if err = s.acquire(); err != nil {
			s.Close()
			return nil, err
		}
	}
	if create {
		if err = safefs.Absent(r, stateName); err != nil {
			s.Close()
			return nil, err
		}
		if err = safefs.SyncDir(parent); err != nil {
			s.Close()
			return nil, err
		}
	}
	return s, nil
}

// OpenReview locks an existing job without creating any files. This
// prevents publication and receipt updates while an output is checked.
func OpenReview(work, object, id string) (*Store, error) {
	s, e := Open(work, object, id, false, false)
	if e != nil {
		return nil, e
	}
	f, e := safefs.OpenRegular(s.root, "job.lock")
	if e != nil {
		s.Close()
		return nil, e
	}
	s.lock = f
	if e = lockFile(f); e != nil {
		s.Close()
		return nil, fmt.Errorf("%w: %v", c.ErrBusy, e)
	}
	return s, nil
}

func (s *Store) acquire() error {
	const name = "job.lock"
	f, err := s.root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if errors.Is(err, os.ErrExist) {
		f, err = safefs.OpenRegular(s.root, name)
	}
	if err != nil {
		return err
	}
	if err = lockFile(f); err != nil {
		f.Close()
		return fmt.Errorf("%w: %v", c.ErrBusy, err)
	}
	s.lock = f
	return nil
}
func (s *Store) Close() {
	if s.lock != nil {
		s.lock.Close()
	}
	s.root.Close()
}

type document struct {
	IndexStop   json.RawMessage `json:"index_stop,omitempty"`
	Expanded    json.RawMessage `json:"expanded,omitempty"`
	Digest      string          `json:"digest"`
	Body        json.RawMessage `json:"body,omitempty"`
	Publication json.RawMessage `json:"publication,omitempty"`
	Validation  json.RawMessage `json:"validation,omitempty"`
}

func checksum(b []byte) string { sum := sha256.Sum256(b); return hex.EncodeToString(sum[:]) }
func (s *Store) Save(st *State) error {
	if s.lock == nil {
		return c.ErrGrant
	}
	if st.Phase == indexStopPhase || !validCapacity(st.Plan, st.Plan.ID) {
		return c.ErrCorrupt
	}
	if extended(st) {
		w := PageWriter{store: s, state: st}
		if e := w.commitExpanded(st); !errors.Is(e, errInline) {
			return e
		}
	}
	return s.inline(st)
}
func (s *Store) inline(st *State) error {
	if s.lock == nil {
		return c.ErrGrant
	}
	body, err := json.Marshal(st)
	if err != nil {
		return err
	}
	b, err := json.Marshal(document{Digest: checksum(body), Body: body})
	if err != nil {
		return err
	}
	if len(b) > MaxState {
		return ErrCheckpointSize
	}
	return safefs.Replace(s.root, stateName, b)
}
func (s *Store) Load(id string) (*State, error) {
	return s.LoadWithDigest(id, nil)
}

// LoadWithDigest optionally returns the checksum of the exact checkpoint
// just read. The digest identifies a snapshot, never an access grant.
func (s *Store) LoadWithDigest(id string, digest *string) (*State, error) {
	f, e := safefs.OpenRegular(s.root, stateName)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, MaxState+1))
	if e != nil {
		return nil, e
	}
	var d document
	var st State
	if len(b) > MaxState || json.Unmarshal(b, &d) != nil {
		return nil, c.ErrCorrupt
	}
	if len(d.IndexStop) != 0 {
		return d.loadIndexStop(id, digest)
	}
	if len(d.Expanded) != 0 {
		if len(d.Body) != 0 || len(d.Validation) != 0 || len(d.Publication) != 0 || checksum(d.Expanded) != d.Digest {
			return nil, c.ErrCorrupt
		}
		p, e := s.restoreExpanded(id, d.Expanded, len(b))
		if e != nil {
			return nil, e
		}
		st = *p
	} else if len(d.Validation) != 0 {
		if len(d.Body) != 0 || len(d.Publication) != 0 || checksum(d.Validation) != d.Digest {
			return nil, c.ErrCorrupt
		}
		p, e := s.restoreValidation(id, d.Validation, MaxState-len(b))
		if e != nil {
			return nil, e
		}
		st = *p
	} else if len(d.Publication) != 0 {
		if len(d.Body) != 0 || checksum(d.Publication) != d.Digest {
			return nil, c.ErrCorrupt
		}
		p, e := s.restorePublication(id, d.Publication, MaxState-len(b))
		if e != nil {
			return nil, e
		}
		st = *p
	} else if checksum(d.Body) != d.Digest || json.Unmarshal(d.Body, &st) != nil {
		return nil, c.ErrCorrupt
	}
	if st.Phase == indexStopPhase || !validCapacity(st.Plan, id) || st.Plan.ID != id || st.Report.Summary.JobID != id || st.Plan.Schema != c.Schema || !ValidID(st.Digest) || !st.Plan.Request.Read.Valid() {
		return nil, c.ErrCorrupt
	}
	w := st.Plan.Request.Read
	if st.Cursor < w.Offset || st.Cursor > w.End() || st.Checked < 0 || st.Checked > st.Markers.Headers() {
		return nil, c.ErrCorrupt
	}
	if pinned := st.Plan.Request.ReplayAt != ""; pinned != strings.Contains(st.Plan.Algorithm, c.ReplayPointVersion) || pinned && !policy.BoundPlan(st.Plan, c.Grant{PlanID: id}) {
		return nil, c.ErrCorrupt
	}
	if paced := st.Plan.Request.Paced(); paced != strings.Contains(st.Plan.Algorithm, c.ReadRateVersion) || paced && !policy.BoundPlan(st.Plan, c.Grant{PlanID: id}) {
		return nil, c.ErrCorrupt
	}
	if st.Report.Summary.ReadBytes < 0 || st.Report.Summary.Written < 0 {
		return nil, c.ErrCorrupt
	}
	for _, group := range st.Markers.Groups {
		for _, list := range [][]int64{group.Headers, group.Footers} {
			for i, x := range list {
				if x < w.Offset || x >= st.Cursor || i > 0 && x <= list[i-1] {
					return nil, c.ErrCorrupt
				}
			}
		}
	}
	if !st.validCapture() || !st.validReplayCatalog() || !st.validDiscovery() || !st.validAssemblies() || !st.validMemberPartitions() || !st.validInodes() || !st.validStop() || !st.ValidBatch() || !st.ValidCopyState() || !st.validRepeats() || !st.ValidTrimState() || !st.ValidPreviewState() || !st.validFreeScan() || !st.validScanCheckpoint() || !st.validCarveThresholds() || !st.validPrefixRecords() || !st.validWindows() {
		return nil, c.ErrCorrupt
	}
	if digest != nil {
		*digest = d.Digest
	}
	return &st, nil
}
