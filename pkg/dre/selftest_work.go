package dre

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"slices"

	"github.com/zorrozou/dre/internal/job"
	"github.com/zorrozou/dre/internal/selfcheck"
)

// SelfTestIn runs the memory checks, then creates a private child of an
// existing, trusted directory. It only approves jobs on its own generated
// image. Do not use a source volume or a shared untrusted directory.
func SelfTestIn(ctx context.Context, work string) (report SelfTestReport, err error) {
	report, err = SelfTest(ctx)
	report.Mode = "workspace"
	if err != nil {
		return report, err
	}
	report.Passed = false
	record := func(name string, n int, e error) error {
		if e != nil {
			n = 0
		}
		report.Checks = append(report.Checks, SelfTestCheck{Name: name, Passed: e == nil, Count: n})
		return safeCheckError(e)
	}
	if err = ctx.Err(); err != nil {
		return report, err
	}
	box, e := selfcheck.NewScratch(work)
	if e != nil {
		return report, record("scratch", 0, e)
	}
	defer func() {
		cleanup := record("cleanup", 1, box.Close())
		if cleanup != nil {
			err = errors.Join(err, cleanup)
			report.RetainedScratch = box.Name()
		}
		if err == nil {
			err = ctx.Err()
		}
		report.Passed = err == nil
	}()
	s := testWorkspace{box: box, body: selfcheck.Gzip()}
	image := selfcheck.Image(s.body)
	s.pin = MemberDigest{ID: "data", SHA256: checkDigest(image)}
	s.size = int64(len(image))
	if err = record("scratch", 1, box.Init(image)); err != nil {
		return report, err
	}
	for _, stage := range []struct {
		name  string
		count int
		run   func(context.Context) error
	}{
		{"preview", 1, s.preview},
		{"delivery", 2, s.deliver},
		{"resume", 2, s.resume},
		{"offline_verify", 2, s.verify},
	} {
		if err = ctx.Err(); err != nil {
			return report, err
		}
		stepErr := stage.run(ctx)
		if ctx.Err() != nil {
			stepErr = ctx.Err()
		}
		if err = record(stage.name, stage.count, stepErr); err != nil {
			return report, err
		}
	}
	return report, nil
}

func safeCheckError(e error) error {
	if e == nil {
		return nil
	}
	for _, k := range []error{context.Canceled, context.DeadlineExceeded, ErrUnsafe, ErrBusy, ErrIdentity, ErrGrant, ErrConflict, ErrRange, ErrBudget, ErrCorrupt, fs.ErrNotExist, fs.ErrPermission, fs.ErrExist} {
		if errors.Is(e, k) {
			return k
		}
	}
	return errors.New("workspace check failed")
}
func checkDigest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

type testWorkspace struct {
	box      *selfcheck.Scratch
	body     []byte
	pin      MemberDigest
	size     int64
	plan     PlanSpec
	receipts []Receipt
	snapshot string
}

func (s *testWorkspace) prepare(preview bool) (PlanSpec, error) {
	q := Request{Drivers: []string{"romfs"}, IncludeLive: true, StreamFormats: []string{"gzip"}, MemberSHA256: []MemberDigest{s.pin}, ReportOnly: preview}
	if preview {
		q.PreviewBudget = 5
	} else {
		q.Jobs = 2
	}
	if e := s.box.Bind(&q, !preview); e != nil {
		return PlanSpec{}, e
	}
	p, e := Plan(q)
	if e != nil {
		return PlanSpec{}, e
	}
	if e = s.box.Register(p); e != nil {
		return PlanSpec{}, e
	}
	return p, nil
}

func (s *testWorkspace) inspect(r Report) (string, error) {
	if len(r.VerifiedMembers) != 1 || r.VerifiedMembers[0].MemberDigest != s.pin || r.VerifiedMembers[0].Bytes != s.size || len(r.Candidates) != 2 {
		return "", ErrCorrupt
	}
	var member string
	empty := false
	for _, a := range r.Candidates {
		if a.Driver != "romfs" || a.File == nil || a.File.Size != a.Readable {
			return "", ErrCorrupt
		}
		if a.Readable == 0 {
			empty = true
			continue
		}
		if len(a.File.Links) != 2 || a.Readable != int64(len(s.body)) || a.Stream == nil || len(a.Stream.Records) != 1 {
			return "", ErrCorrupt
		}
		v := a.Stream.Records[0]
		if v.Driver != "gzip" || v.Result != "passed" || v.Region != (Span{Length: a.Readable}) {
			return "", ErrCorrupt
		}
		member = a.ID
	}
	if !empty || member == "" {
		return "", ErrCorrupt
	}
	return member, nil
}
func (s *testWorkspace) preview(ctx context.Context) error {
	p, e := s.prepare(true)
	if e != nil {
		return e
	}
	if _, e = Run(ctx, p, Grant{}); !errors.Is(e, ErrGrant) {
		return ErrCorrupt
	}
	grant := Grant{PlanID: p.ID}
	r, e := Run(ctx, p, grant)
	if e != nil {
		return e
	}
	id, e := s.inspect(r)
	if e != nil {
		return e
	}
	if len(r.Receipts) != 0 || r.Summary.Preview == nil || r.Summary.Preview.Files != 2 || r.Summary.Preview.Written != int64(len(s.body)) {
		return ErrCorrupt
	}
	d, e := Diagnose(ctx, p.Request.Work, p.ID, "")
	if e != nil {
		return e
	}
	if !d.Finished || !d.SampleEligible || d.OutputFiles != 0 || d.Mode != "estimate" {
		return ErrCorrupt
	}
	items := []SampleRange{{CandidateID: id, Logical: Span{Offset: 15, Length: 5}}}
	v, e := ReadSamples(ctx, p, grant, d.Snapshot, items)
	if e != nil {
		return e
	}
	if len(v.Samples) != 1 || !bytes.Equal(v.Samples[0].Bytes, []byte("12345")) || v.Usage.Used != 5 {
		return ErrCorrupt
	}
	if _, e = ReadSamples(ctx, p, grant, d.Snapshot, items); !errors.Is(e, ErrIdentity) {
		return ErrCorrupt
	}
	next, e := Diagnose(ctx, p.Request.Work, p.ID, "")
	if e != nil {
		return e
	}
	if next.Snapshot == d.Snapshot || next.SampleEligible || next.PreviewRemaining == nil || *next.PreviewRemaining != 0 {
		return ErrCorrupt
	}
	if _, e = ReadSamples(ctx, p, grant, next.Snapshot, items); !errors.Is(e, ErrBudget) {
		return ErrCorrupt
	}
	return nil
}
func (s *testWorkspace) deliver(ctx context.Context) error {
	p, e := s.prepare(false)
	if e != nil {
		return e
	}
	r, e := Run(ctx, p, Grant{PlanID: p.ID})
	s.box.Outputs(p.ID, r.Receipts)
	if e != nil {
		return e
	}
	id, e := s.inspect(r)
	if e != nil {
		return e
	}
	if len(r.Receipts) != 2 || r.Summary.Written != int64(len(s.body)) || r.Summary.ExportWorkers != 2 {
		return ErrCorrupt
	}
	for _, entry := range r.Receipts {
		var data []byte
		if entry.CandidateID == id {
			data = s.body
		}
		if !entry.Verified || entry.SHA256 != checkDigest(data) || entry.Logical != (Span{Length: int64(len(data))}) {
			return ErrCorrupt
		}
	}
	if (r.Receipts[0].CandidateID == id) == (r.Receipts[1].CandidateID == id) {
		return ErrCorrupt
	}
	s.plan, s.receipts = p, r.Receipts
	return nil
}
func (s *testWorkspace) resume(ctx context.Context) error {
	p := s.plan
	grant := Grant{PlanID: p.ID}
	r, e := Resume(ctx, p, grant)
	if e != nil {
		return e
	}
	if !slices.Equal(r.Receipts, s.receipts) {
		return ErrCorrupt
	}
	d, e := Diagnose(ctx, p.Request.Work, p.ID, "")
	if e != nil {
		return e
	}
	if !d.Finished || d.Mode != "delivery" || d.OutputFiles != 2 || d.Written != int64(len(s.body)) {
		return ErrCorrupt
	}
	locker, e := job.OpenReview(p.Request.Work, p.WorkObject, p.ID)
	if e != nil {
		return e
	}
	defer locker.Close()
	if _, e = Verify(ctx, p, grant, VerifyOptions{Snapshot: d.Snapshot}); !errors.Is(e, ErrBusy) {
		return ErrCorrupt
	}
	s.snapshot = d.Snapshot
	return nil
}
func (s *testWorkspace) verify(ctx context.Context) error {
	if e := s.box.Detach(); e != nil {
		return e
	}
	p := s.plan
	v, e := Verify(ctx, p, Grant{PlanID: p.ID}, VerifyOptions{Snapshot: s.snapshot})
	if e != nil {
		return e
	}
	if !v.AllVerified || v.Total != 2 || v.Matched != 2 || v.MatchedBytes != int64(len(s.body)) {
		return ErrCorrupt
	}
	return nil
}
