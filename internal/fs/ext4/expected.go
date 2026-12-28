package ext4

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type extentTarget struct {
	File            f.ExpectedFile
	num, generation uint32
}

var _ f.Targeted = Driver{}
var _ f.Targeted = formerDriver{}

func parseExpected(t f.ExpectedFile) (*extentTarget, error) {
	num, e := strconv.ParseUint(t.Object, 10, 32)
	if e != nil || num < 1 || strconv.FormatUint(num, 10) != t.Object {
		return nil, f.ErrRange
	}
	gen, e := strconv.ParseUint(t.Generation, 10, 32)
	if e != nil || strconv.FormatUint(gen, 10) != t.Generation || t.Size < 1 || t.Size > 1<<50 || len(t.SHA256) != 64 {
		return nil, f.ErrRange
	}
	if _, e := hex.DecodeString(t.SHA256); e != nil {
		return nil, f.ErrRange
	}
	return &extentTarget{File: t, num: uint32(num), generation: uint32(gen)}, nil
}

func (cfg Driver) WithExpectedFile(t f.ExpectedFile) (f.Driver, error) {
	if cfg.emptyOnly || cfg.backup || cfg.methods != 0 && cfg.methods != journalMethod {
		return nil, f.ErrRange
	}
	v, e := parseExpected(t)
	if e != nil {
		return nil, e
	}
	cfg.target = v
	cfg.methods = journalMethod
	return cfg, nil
}

func (cfg formerDriver) WithExpectedFile(t f.ExpectedFile) (f.Driver, error) {
	if cfg.home || cfg.orphans || cfg.prior == "" || cfg.current == nil {
		return nil, f.ErrRange
	}
	v, e := parseExpected(t)
	if e != nil {
		return nil, e
	}
	cfg.target = v
	return cfg, nil
}

// A native request must agree with the released inode on disk as well as
// its committed history. Do not visit other files to obtain alternatives.
func (s *scanner) openExpected(ctx context.Context, t extentTarget) (f.Scanner, error) {
	return s.checkedExpected(ctx, t, false)
}
func (s *scanner) checkedExpected(ctx context.Context, t extentTarget, emptyVerified bool) (f.Scanner, error) {
	d := s.d
	list := &f.ObjectList{Issues: slices.Clone(s.issues)}
	stop := func(why string, e error) (f.Scanner, error) {
		if e != nil && !isolated(e) && !errors.Is(e, jbd2.ErrUnsupported) {
			return nil, e
		}
		list.Objects = nil
		list.Issues = append(list.Issues, f.Finding{Check: "native extent identity", Result: "unavailable", Reason: why})
		return list, nil
	}
	n := int64(t.num)
	if !d.metadata || n < d.firstInode || d.systemInode(t.num) || n > d.inodes || d.lastOrphan != 0 || d.orphanPresent && !emptyVerified {
		return stop("native inode geometry or orphan state", nil)
	}
	active, e := d.allocation(ctx, (n-1)/d.ipg, (n-1)%d.ipg, true)
	if active || e != nil {
		return stop("native inode in use or bitmap invalid", e)
	}
	now, e := d.inodeAt(ctx, n)
	if e != nil || now.kind != modeFile || now.links != 0 || now.dtime == 0 || now.gen != t.generation || now.flags&(inlineFlag|encryptedFlag|eaInodeFlag|4) != 0 {
		return stop("native released inode identity mismatch", e)
	}
	h, e := s.journal(ctx)
	if e != nil || h == nil || h.problem != "" || len(h.index.Transactions) == 0 || h.index.Barrier != "" || h.index.Rejected != 0 {
		return stop("native history unavailable or discontinuous", e)
	}
	if h.external != "" {
		proof, err := h.checkExternalTerminal(ctx, now, d.block)
		if err != nil {
			return stop("external terminal inode unavailable", err)
		}
		list.Issues = append(list.Issues, proof)
		if proof.Result != "matched" {
			return list, nil
		}
	}
	if e = h.buildPages(ctx, d.id); e != nil {
		return stop("native transactions unavailable", e)
	}
	list.Issues = append(list.Issues, f.Finding{Check: "native extent identity", Result: "deleted", Reason: fmt.Sprintf("inode %d generation %d, current bit free, deletion time %d, %d journal transactions", n, now.gen, now.dtime, len(h.index.Transactions))})
	prior := formerFiles{vol: s.vol, target: &t, d: d, h: h, local: &now}
	if e := prior.enumerate(ctx, list); e != nil {
		return stop("incomplete native deletion history", e)
	}
	return list, nil
}
