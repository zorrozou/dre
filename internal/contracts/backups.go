package contracts

// BackupCopy records a checked page relative to the authorized volume.
// Slot zero is reserved for the primary header, never an extra replica.
type BackupCopy struct {
	Span
	Slot       uint64 `json:"slot"`
	PageSHA256 string `json:"page_sha256"`
}

// BackupLayout groups only headers that agree on the canonical bytes.
// A layout describes observed metadata, not ownership of any data blocks.
type BackupLayout struct {
	VolumeID     string            `json:"volume_id"`
	LayoutSHA256 string            `json:"layout_sha256"`
	Size         int64             `json:"size"`
	BlockSize    int64             `json:"block_size"`
	Fields       map[string]uint64 `json:"fields,omitempty"`
	Primary      *BackupCopy       `json:"primary,omitempty"`
	Copies       []BackupCopy      `json:"copies,omitempty"`
	Status       string            `json:"status"`
}

type BackupSurvey struct {
	Complete     bool `json:"complete"`
	Layouts      int  `json:"layouts"`
	Copies       int  `json:"copies"`
	Corroborated int  `json:"corroborated"`
	Conflicts    int  `json:"conflicts"`
}
