package contracts

// PayloadLimit counts bytes submitted as data for the selected logical
// output. This is neither source I/O nor allocated space on the destination.
// The zero value preserves the original logical-only plan and report.
type PayloadLimit struct {
	Limit     int64 `json:"limit"`
	Eligible  int64 `json:"eligible"`
	Planned   int64 `json:"planned"`
	Omitted   int64 `json:"omitted"`
	ZeroBytes int64 `json:"planned_holes"`
}

const PayloadVersion = "+payload-limit/1"
