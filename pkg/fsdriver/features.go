package fsdriver

// Features describes a driver's declared scope. It is never evidence about
// any input volume. Selection, authorization and Probe remain independent.
type Features struct {
	Live              bool     `json:"live"`
	Deleted           bool     `json:"deleted"`
	RetainedSnapshots bool     `json:"retained_snapshots"`
	MergedNamespace   bool     `json:"merged_namespace"`
	Codecs            []string `json:"codecs,omitempty"`
}

// Describer is an optional, deterministic declaration on a trusted driver.
// It must not open sources, probe devices or depend on a pending job.
// A driver without this interface has unknown scope, not implicit support.
type Describer interface {
	Features() Features
}
