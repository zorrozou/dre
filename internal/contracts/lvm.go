package contracts

type LVMInspectOptions struct {
	History bool   `json:"history,omitempty"`
	Backup  string `json:"backup,omitempty"`
}

// LVMInventory contains only verified structural fields and observations.
// Device paths and host hints from untrusted metadata are never exported.
type LVMInventory struct {
	Status string     `json:"status"`
	Inputs []LVMInput `json:"inputs"`
	Groups []LVMGroup `json:"groups,omitempty"`
	Issues []string   `json:"issues,omitempty"`
}

type LVMInput struct {
	ID          string    `json:"id"`
	Size        int64     `json:"size"`
	Status      string    `json:"status"`
	PV          string    `json:"pv,omitempty"`
	Backup      *LVMCopy  `json:"backup,omitempty"`
	LabelSector int       `json:"label_sector"`
	LabelDigest string    `json:"label_digest,omitempty"`
	DeviceBytes int64     `json:"device_bytes,omitempty"`
	Data        []Span    `json:"data,omitempty"`
	Areas       []LVMArea `json:"metadata_areas,omitempty"`
	Issues      []string  `json:"issues,omitempty"`
}

type LVMArea struct {
	Span
	Status string    `json:"status"`
	Digest string    `json:"header_digest,omitempty"`
	Copies []LVMCopy `json:"copies,omitempty"`
	Reason string    `json:"reason,omitempty"`
}

type LVMCopy struct {
	Kind     string `json:"kind"`
	Status   string `json:"status"`
	Ranges   []Span `json:"ranges,omitempty"`
	Digest   string `json:"digest,omitempty"`
	VG       string `json:"vg,omitempty"`
	Sequence uint64 `json:"sequence,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

// Groups with different text digests are separate hypotheses, even when
// the volume group UUID and transaction numbers agree.
type LVMGroup struct {
	ID          string        `json:"id"`
	Name        string        `json:"name"`
	Sequence    uint64        `json:"sequence"`
	Digest      string        `json:"digest"`
	ExtentBytes int64         `json:"extent_bytes"`
	Status      string        `json:"status"`
	Backup      string        `json:"backup,omitempty"`
	Committed   []string      `json:"committed_by,omitempty"`
	PVs         []LVMPhysical `json:"physical_volumes"`
	LVs         []LVMVolume   `json:"logical_volumes,omitempty"`
	Issues      []string      `json:"issues,omitempty"`
}

type LVMPhysical struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Extents     int64  `json:"extents"`
	Start       int64  `json:"start"`
	DeviceBytes int64  `json:"device_bytes,omitempty"`
	Input       string `json:"input,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

type LVMVolume struct {
	ID       string       `json:"id"`
	Name     string       `json:"name"`
	Size     int64        `json:"size"`
	Visible  bool         `json:"visible"`
	Segments []LVMSegment `json:"segments,omitempty"`
	Issues   []string     `json:"issues,omitempty"`
}

type LVMSegment struct {
	Span
	Kind        string      `json:"kind"`
	Unit        int64       `json:"unit,omitempty"`
	Columns     []LVMColumn `json:"columns,omitempty"`
	Origin      string      `json:"origin,omitempty"`
	Store       string      `json:"cow_store,omitempty"`
	Pool        string      `json:"pool,omitempty"`
	Metadata    string      `json:"metadata,omitempty"`
	Data        string      `json:"data,omitempty"`
	External    string      `json:"external_origin,omitempty"`
	Device      uint32      `json:"device_id,omitempty"`
	Transaction uint64      `json:"transaction_id,omitempty"`
}

type LVMColumn struct {
	PV    string `json:"pv"`
	Start int64  `json:"start_extent"`
}

// LVMOptions selects an LV by name, with optional immutable identifiers.
// An external backup requires exact VG, generation, and metadata digest.
type LVMOptions struct {
	VG       string `json:"vg,omitempty"`
	LV       string `json:"lv"`
	ID       string `json:"lv_id,omitempty"`
	Sequence uint64 `json:"sequence,omitempty"`
	Digest   string `json:"digest,omitempty"`
	Backup   string `json:"backup,omitempty"`
}

type LVMAssembly struct {
	Version         string       `json:"storage_version"`
	Snapshot        *LVMSnapshot `json:"snapshot,omitempty"`
	View            string       `json:"view"`
	LV              string       `json:"lv"`
	ID              string       `json:"lv_id"`
	Length          int64        `json:"length"`
	Selection       string       `json:"selection"`
	InventoryDigest string       `json:"inventory_digest"`
	Group           LVMGroup     `json:"group"`
	Issues          []string     `json:"issues,omitempty"`
}

type LVMSnapshot struct {
	Origin      string `json:"origin"`
	Store       string `json:"store"`
	Chunk       int64  `json:"chunk"`
	Exceptions  int    `json:"exceptions"`
	Tables      int    `json:"tables"`
	TableDigest string `json:"table_digest"`
}
