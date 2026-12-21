package catalog

import (
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"slices"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

// A comparison is a restriction on an otherwise deliverable complete
// candidate. Compute it in the normal validation pass and retain no payload.
// An unqualified name, partial run or invalid structure stays withheld.
type comparison struct {
	h    hash.Hash
	next int64
}

func startComparison(q c.Request, allowed bool, at int64) comparison {
	if len(q.MatchSHA256) == 0 || !allowed || q.ListOnly {
		return comparison{}
	}
	return comparison{h: sha256.New(), next: at}
}
func (d *comparison) add(p content.Piece) {
	if d.h == nil {
		return
	}
	if p.Offset != d.next || int64(len(p.Bytes)) != p.Length || !p.Span.Valid() ||
		p.State != c.Data && p.State != c.Zero && !content.Reconstructed(p.Extent) && !content.Decoded(p.Extent) {
		d.h = nil
		return
	}
	d.h.Write(p.Bytes)
	d.next = p.End()
}
func (d comparison) finish(q c.Request, a *c.Candidate) {
	if len(q.MatchSHA256) == 0 {
		return
	}
	note := c.Finding{Check: "original-sha256", Result: "unavailable", Reason: "a complete eligible object is required for comparison"}
	if d.h != nil && d.next == a.Region.End() && (a.Readable == a.Region.Length && (a.Disposition == "mapped" || a.Disposition == "complete") || a.Disposition == "hypothesis" && ValidHypothesis(q, *a)) {
		a.CheckedSHA256 = hex.EncodeToString(d.h.Sum(nil))
		if _, ok := slices.BinarySearch(q.MatchSHA256, a.CheckedSHA256); ok {
			note.Result = "matched"
			note.Reason = "all logical bytes match a requested digest, name and version remain independent"
			if a.Disposition == "hypothesis" {
				note.Reason = "rendered bytes match a requested digest, the gap layout remains hypothetical"
			}
		} else {
			note.Result = "different"
			note.Reason = "whole object differs from the requested digests"
		}
	}
	if note.Result != "matched" {
		a.Disposition = "withheld"
	}
	a.Evidence = append(a.Evidence, note)
}
