package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"reflect"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/job"
	"github.com/zorrozou/dre/internal/layout/graph"
	"github.com/zorrozou/dre/internal/source"
)

// This pass has its own explicit physical grant. Do not consult any partition,
// mapping, filesystem or parity data before the entire manifest matches.
func verifyCapture(ctx context.Context, q c.Request, files *source.Set, meter *content.Meter, st *job.State, resume bool) error {
	if !q.VerifyCapture {
		return nil
	}
	matches, total, err := graph.CaptureManifest(q)
	if err != nil {
		return err
	}
	if resume && !reflect.DeepEqual(st.Report.CaptureMatches, matches) {
		return c.ErrIdentity
	}
	start := meter.ReadBytes()
	for _, pin := range matches {
		if err = ctx.Err(); err != nil {
			return err
		}
		d := c.ViewDescriptor{ID: "capture/" + pin.Member, Kind: "physical", Read: pin.Read}
		v, e := content.NewMeteredSource(files.Reader(pin.Member), pin.Member, d, nil, int64(q.Window), meter)
		if e != nil {
			return e
		}
		if e = checkCaptureBytes(ctx, v, pin); e != nil {
			return e
		}
	}
	if meter.ReadBytes()-start != total {
		return c.ErrIdentity
	}
	if err = files.Check(); err != nil {
		return err
	}
	st.Report.CaptureMatches = matches
	return nil
}

func checkCaptureBytes(ctx context.Context, v content.View, pin c.CaptureMatch) error {
	h := sha256.New()
	cursor := pin.Read.Offset
	err := v.Read(ctx, pin.Read, func(x content.Piece) error {
		if x.State != c.Data || x.SourceID != pin.Member || x.Offset != cursor || x.Physical != cursor ||
			!pin.Read.Contains(x.Span) || int64(len(x.Bytes)) != x.Length {
			return c.ErrIdentity
		}
		h.Write(x.Bytes)
		cursor = x.End()
		return nil
	})
	if err != nil {
		return err
	}
	if cursor != pin.Read.End() || hex.EncodeToString(h.Sum(nil)) != pin.SHA256 {
		return fmt.Errorf("%w: physical member %s differs from capture", c.ErrIdentity, pin.Member)
	}
	return nil
}
