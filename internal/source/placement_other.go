//go:build !linux

package source

import c "github.com/zorrozou/dre/internal/contracts"

func BlockPlacement(origins []c.Origin, work, output string) (string, error) {
	for _, o := range origins {
		if o.Block != (c.BlockIdentity{}) {
			return "", c.ErrUnsafe
		}
	}
	return "", nil
}
