package fsdriver

import c "github.com/zorrozou/dre/internal/contracts"

type ReplayWindow = c.ReplayWindow
type ReplayCommit = c.ReplayCommit

const MaxReplayDetails = c.MaxReplayDetails

// ReplayCatalogDriver marks a method that only lists committed positions.
// Return a single terminal batch with Replay and no objects, or explicit
// issues if the chain is unavailable. Callers must separately authorize
// a recovery plan. The window is never an input to the recovery driver.
type ReplayCatalogDriver interface {
	Driver
	ReplayCatalogOnly() bool
}
