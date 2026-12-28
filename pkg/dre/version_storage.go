package dre

import "github.com/zorrozou/dre/internal/engine"

// VersionVolume records a data dependency, not a second delivery.
// For a thin volume Origin describes lineage only. Pool transaction
// numbers and object generations are not wall-clock timestamps.
type VersionVolume struct {
	View           string  `json:"view"`
	Kind           string  `json:"kind"`
	VolumeGroupID  string  `json:"vg_id"`
	LV             string  `json:"lv"`
	ID             string  `json:"lv_id"`
	Selection      string  `json:"selection"`
	StorageVersion string  `json:"storage_version"`
	Origin         string  `json:"origin,omitempty"`
	External       string  `json:"external_origin,omitempty"`
	Pool           string  `json:"pool,omitempty"`
	Device         *uint32 `json:"device_id,omitempty"`
	Transaction    *uint64 `json:"transaction_id,omitempty"`
	Capture        string  `json:"capture_consistency,omitempty"`
}

func (s *VersionSource) volumes(q Request, r Report) (bool, error) {
	active, version, e := engine.ActiveLVM(q, r.LVMAssemblies)
	if e != nil {
		return false, e
	}
	s.StorageVersion = version
	directSnapshot := false
	for _, a := range active {
		v := VersionVolume{View: a.View, Kind: "lv", VolumeGroupID: a.Group.ID, LV: a.LV, ID: a.ID, StorageVersion: a.Version, Selection: a.Selection}
		if t := a.Thin; t != nil {
			v.Kind = "thin"
			v.Device = &t.Device
			v.Transaction = &t.Transaction
			v.Capture = t.Capture
			v.Pool = t.Pool
			v.External = t.External
			if t.Origin != "" {
				v.Kind = "thin_snapshot"
				v.Origin = t.Origin
			}
		} else if a.Snapshot != nil {
			v.Kind = "snapshot"
			v.Origin = a.Snapshot.Origin
		}
		if v.View == s.Target && (v.Kind == "snapshot" || v.Kind == "thin_snapshot") {
			directSnapshot = true
		}
		s.Volumes = append(s.Volumes, v)
	}
	return directSnapshot, nil
}
