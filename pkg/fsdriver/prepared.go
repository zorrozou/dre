package fsdriver

import "context"

// StartScanner is valid for the immediately following open in a fresh
// job. It must not retain its caller's context, open files or require
// cleanup if never called. The engine calls it at most once and never
// serializes it into plan, index, report, or recovery state.
type StartScanner func(context.Context) (Scanner, error)

// PreparedDriver optionally carries private discovery results into
// the first open. Prepare must return the same Probe as Probe would, and
// a non-nil StartScanner exactly when a supported volume was matched.
// Its scanner must give the same objects, evidence and cursor semantics
// as Open. A resumed job can always fall back to the ordinary Open path.
type PreparedDriver interface {
	Driver
	Prepare(context.Context, Volume) (Probe, StartScanner, error)
}
