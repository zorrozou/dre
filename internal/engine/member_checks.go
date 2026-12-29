package engine

import (
	"fmt"
	"reflect"

	"github.com/zorrozou/dre/internal/carve/raw"
	c "github.com/zorrozou/dre/internal/contracts"
)

// Records are added only on a complete matched logical stream. No recovery
// driver sees any unverified view requested by a caller. Missing data must
// never hash as the concatenation of the surviving bytes.
type memberChecks struct {
	trackBatches bool
	regionHashes []byte
	discovery    *hashDiscovery
	block        int64
	partial      bool
	raw          *raw.Plan
	expected     map[string]string
	verified     []c.VerifiedMember
}

func newMemberChecks(q c.Request) *memberChecks {
	x := &memberChecks{trackBatches: q.TrackBatches, block: q.RawBlockSize, partial: q.AllowPartial}
	if len(q.MemberSHA256) != 0 {
		x.expected = make(map[string]string, len(q.MemberSHA256))
		for _, v := range q.MemberSHA256 {
			x.expected[v.ID] = v.SHA256
		}
	}
	return x
}

func (x *memberChecks) wanted(id string) bool { return x.expected[id] != "" }

func (x *memberChecks) record(id string, n int64, gaps bool, digest string) error {
	if !x.wanted(id) {
		return nil
	}
	if n <= 0 || gaps || x.expected[id] != digest {
		return fmt.Errorf("%w: logical member %s has gaps or does not match expected SHA-256", c.ErrIdentity, id)
	}
	x.verified = append(x.verified, c.VerifiedMember{MemberDigest: c.MemberDigest{ID: id, SHA256: digest}, Bytes: n})
	delete(x.expected, id)
	return nil
}

func (x *memberChecks) finish(r *c.Report, resume bool) error {
	if len(x.expected) != 0 {
		return fmt.Errorf("%w: not all requested member digests could be verified", c.ErrIdentity)
	}
	if resume && !reflect.DeepEqual(x.verified, r.VerifiedMembers) {
		return c.ErrIdentity
	}
	r.VerifiedMembers = x.verified
	return nil
}
