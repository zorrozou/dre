package graph

import (
	"encoding/hex"
	"fmt"
	"math"
	"strings"

	c "github.com/zorrozou/dre/internal/contracts"
)

// Require a positive explicit window. A missing or short length must never
// implicitly authorize hashing a whole disk. Normalize only the private copy.
func prepareCapture(m *c.MemberSpec) error {
	if m.Capture == nil {
		return nil
	}
	pin := *m.Capture
	if !m.Read.Valid() || m.MissingBytes != 0 || len(m.Gaps) != 0 {
		return fmt.Errorf("%w: capture needs an explicit intact physical member window", c.ErrGrant)
	}
	if !validDigest(pin.SHA256) {
		return fmt.Errorf("%w: capture SHA-256", c.ErrRange)
	}
	pin.SHA256 = strings.ToLower(pin.SHA256)
	m.Capture = &pin
	return nil
}

func validDigest(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// CaptureManifest validates the normalized physical scope without opening
// any input. Also used by offline job verification. Logical member digests
// apply later, to the assembled view, and are independent of this check.
func CaptureManifest(q c.Request) ([]c.CaptureMatch, int64, error) {
	g := q.Storage
	if !q.VerifyCapture {
		if g != nil {
			for _, m := range g.Members {
				if m.Capture != nil {
					return nil, 0, fmt.Errorf("%w: capture pins require --verify-capture", c.ErrGrant)
				}
			}
		}
		return nil, 0, nil
	}
	if g == nil || len(g.Members) == 0 || len(g.Members) > maxMembers || len(q.Gaps) != 0 {
		return nil, 0, fmt.Errorf("%w: verify-capture requires storage without logical gaps", c.ErrGrant)
	}
	var total int64
	var batch, last string
	seen := make(map[string]bool)
	var matches []c.CaptureMatch
	for _, m := range g.Members {
		if !validName(m.ID) || m.ID <= last {
			return nil, 0, c.ErrIdentity
		}
		last = m.ID
		if m.MissingBytes != 0 {
			if m.MissingBytes < 0 || m.Device || m.Path != "" || m.Read != (c.Span{}) || m.Capture != nil || len(m.Gaps) > 0 {
				return nil, 0, c.ErrGrant
			}
			continue
		}
		p := m.Capture
		if p == nil || !validName(p.Batch) || !validName(p.Source) || !m.Read.Valid() || len(m.Gaps) > 0 ||
			!validDigest(p.SHA256) || strings.ToLower(p.SHA256) != p.SHA256 {
			return nil, 0, fmt.Errorf("%w: invalid or missing physical capture for member %s", c.ErrGrant, m.ID)
		}
		if (batch != "" && p.Batch != batch) || seen[p.Source] {
			return nil, 0, fmt.Errorf("%w: capture batch differs or source repeated", c.ErrIdentity)
		}
		batch = p.Batch
		seen[p.Source] = true
		if total > math.MaxInt64-m.Read.Length {
			return nil, 0, c.ErrBudget
		}
		total += m.Read.Length
		matches = append(matches, c.CaptureMatch{Member: m.ID, Read: m.Read, CaptureDigest: *p})
	}
	if len(matches) == 0 {
		return nil, 0, c.ErrGrant
	}
	if q.Budget.ReadBytes != 0 && q.Budget.ReadBytes < total {
		return nil, 0, c.ErrBudget
	}
	return matches, total, nil
}
