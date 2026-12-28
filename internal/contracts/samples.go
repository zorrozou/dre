package contracts

const (
	SampleVersion    = "+samples/1"
	MaxPreviewBudget = 64 << 10
	MaxSampleBytes   = 4096
	MaxSampleRanges  = 16
)

// PreviewUsage counts bytes released by the job, including repeated
// requests for the same window. This is independent of source read cost.
type PreviewUsage struct {
	Limit int64 `json:"limit"`
	Used  int64 `json:"used"`
	Calls int64 `json:"calls"`
}

type SampleRange struct {
	CandidateID string `json:"candidate_id"`
	Logical     Span   `json:"logical"`
}

// Only the explicit preview response carries bytes (base64 in JSON).
// Never add these fields to Report, State, index data, events or stats.
type Sample struct {
	SampleRange
	Driver         string `json:"driver"`
	CandidateGrade string `json:"candidate_grade"`
	Disposition    string `json:"disposition"`
	Part           Span   `json:"part"`
	LimitedFrom    int64  `json:"limited_from,omitempty"`
	Direct         int64  `json:"direct,omitempty"`
	KnownZero      int64  `json:"known_zero,omitempty"`
	Rebuilt        int64  `json:"rebuilt,omitempty"`
	Decoded        int64  `json:"decoded,omitempty"`
	SHA256         string `json:"sha256"`
	Bytes          []byte `json:"base64"`
}

type SampleResponse struct {
	JobID        string       `json:"job_id"`
	FromSnapshot string       `json:"from_snapshot"`
	ReadBytes    int64        `json:"read_bytes"`
	Usage        PreviewUsage `json:"preview_usage"`
	Samples      []Sample     `json:"samples"`
}
