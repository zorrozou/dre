package fsdriver

import c "github.com/zorrozou/dre/internal/contracts"

type ExpectedFile = c.ExpectedFile

// Targeted is implemented only by methods which can resolve a historical
// object using an independent digest. The binding must not perform I/O.
// Only return the requested generation and length, set RequireDigest and
// record the sources of each run. The engine enforces identity, ambiguity,
// complete coverage and the digest independently before delivery.
type Targeted interface {
	Driver
	WithExpectedFile(ExpectedFile) (Driver, error)
}
