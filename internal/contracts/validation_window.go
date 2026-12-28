package contracts

// ValidationWindow applies to a single candidate, not to total reads or
// initial marker discovery. It is resolved for each applicable driver.
type ValidationWindow struct {
	Driver string `json:"driver"`
	Kind   string `json:"kind"`
	Bytes  int64  `json:"bytes"`
}
