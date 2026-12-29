package driver

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	c "github.com/zorrozou/dre/internal/contracts"
)

// BatchRules binds exactly the discovery semantics, independent of the
// source path, snapshot topology and delivery options. Binary literals
// must not be converted to UTF-8. A change to an Accept function must
// also bump the driver revision or the shared algorithm version.
func BatchRules(ds []Driver, rules []c.FileRule) (string, error) {
	type signature struct {
		Name, Revision      string
		Header, Footer      []byte
		Alternatives        [][]byte
		Offset              int64
		ProbeSize, ProbeMin int
		Accept              bool
	}
	if len(ds) == 0 {
		return "", c.ErrGrant
	}
	var keys []signature
	for _, d := range ds {
		if d.Blocks != nil {
			return "", fmt.Errorf("%w: batch indexes require signature drivers", c.ErrGrant)
		}
		k := signature{Name: d.Name, Revision: d.Revision, Header: []byte(d.Header), Footer: []byte(d.Footer), Offset: d.Offset, ProbeSize: d.ProbeSize, ProbeMin: d.ProbeMin, Accept: d.Accept != nil}
		for _, h := range d.Alternatives {
			k.Alternatives = append(k.Alternatives, []byte(h))
		}
		keys = append(keys, k)
	}
	b, e := json.Marshal(struct {
		Algorithm, Version string
		Keys               []signature
		Rules              []c.FileRule
	}{c.Algorithm, c.BatchIndexVersion, keys, rules})
	if e != nil {
		return "", e
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}
