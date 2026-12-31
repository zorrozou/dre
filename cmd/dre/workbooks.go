package main

import (
	"context"
	"encoding/json"
	"flag"
	"io"

	"github.com/zorrozou/dre/pkg/dre"
)

func findWorkbooks(ctx context.Context, fs *flag.FlagSet, parse func() error, enc *json.Encoder, in io.Reader) error {
	var opt dre.WorkbookBatchOptions
	path := fs.String("plan", "", "approved recovery plan")
	approved := fs.String("approve", "", "original reviewed plan ID")
	fs.StringVar(&opt.Snapshot, "snapshot", "", "current job checksum from query --stats")
	fs.Func("candidate", "explicit whole delivery ID, repeat for up to 64 distinct IDs", func(id string) error {
		if len(opt.CandidateIDs) >= dre.MaxWorkbookBatch {
			return dre.ErrRange
		}
		opt.CandidateIDs = append(opt.CandidateIDs, id)
		return nil
	})
	fs.Int64Var(&opt.MaxRead, "max-read", 0, "total receipt bytes including duplicate deliveries, at most 64 MiB")
	fs.Int64Var(&opt.MaxExpanded, "max-expanded", 0, "total expanded ZIP bytes for distinct inputs, at most 64 MiB")
	fs.IntVar(&opt.Query.Limit, "limit", 0, "maximum positions across all groups, 1..256")
	fs.BoolVar(&opt.Query.Contains, "contains", false, "match a case-sensitive literal substring within one cell")
	stdin := fs.Bool("text-stdin", false, "read one literal text line from standard input, up to 1024 UTF-8 bytes")
	if e := parse(); e != nil {
		return e
	}
	if !*stdin || *path == "" || *approved == "" || len(opt.CandidateIDs) == 0 || opt.Snapshot == "" {
		return dre.ErrGrant
	}
	if opt.Query.Limit < 1 || opt.Query.Limit > dre.MaxWorkbookHits || opt.MaxRead < 1 || opt.MaxRead > dre.MaxWorkbookBytes || opt.MaxExpanded < 1 || opt.MaxExpanded > dre.MaxWorkbookBytes {
		return dre.ErrRange
	}
	plan, e := readSpec[dre.PlanSpec](*path)
	if e != nil {
		return e
	}
	if *approved != plan.ID {
		return dre.ErrGrant
	}
	opt.Query.Text, e = workbookTerm(in)
	if e != nil {
		return e
	}
	result, e := dre.FindWorkbooks(ctx, plan, dre.Grant{PlanID: *approved}, opt)
	if e != nil {
		return e
	}
	enc.SetIndent("", "")
	return enc.Encode(result)
}
