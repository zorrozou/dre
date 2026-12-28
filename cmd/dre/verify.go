package main

import (
	"context"
	"encoding/json"
	"flag"
	"strconv"

	"github.com/zorrozou/dre/pkg/dre"
)

type verifyExit int

func (code verifyExit) Error() string { return "output verification result " + strconv.Itoa(int(code)) }

func verifyOutput(ctx context.Context, fs *flag.FlagSet, parse func() error, enc *json.Encoder) error {
	var opt dre.VerifyOptions
	path := fs.String("plan", "", "approved recovery plan, sources may be offline")
	approval := fs.String("approve", "", "original reviewed plan ID")
	fs.StringVar(&opt.Snapshot, "snapshot", "", "checkpoint checksum from query --stats")
	fs.IntVar(&opt.Offset, "offset", 0, "start at this zero-based receipt index")
	fs.IntVar(&opt.Limit, "limit", 0, "number of receipts to verify (1 to 256, default all or 256 with --details)")
	fs.Int64Var(&opt.MaxBytes, "max-bytes", 0, "logical receipt bytes to admit, stop before the first overrun")
	fs.BoolVar(&opt.Details, "details", false, "return one row for each checked receipt")
	if e := parse(); e != nil {
		return e
	}
	if *path == "" || *approval == "" || opt.Snapshot == "" {
		return dre.ErrGrant
	}
	invalid := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "limit" && opt.Limit <= 0 || f.Name == "max-bytes" && opt.MaxBytes <= 0 {
			invalid = true
		}
	})
	if invalid {
		return dre.ErrRange
	}
	p, e := readSpec[dre.PlanSpec](*path)
	if e != nil {
		return e
	}
	result, e := dre.Verify(ctx, p, dre.Grant{PlanID: *approval}, opt)
	if e != nil {
		return e
	}
	if e = enc.Encode(result); e != nil {
		return e
	}
	if len(result.Issues) > 0 {
		return verifyExit(2)
	}
	if result.Stop == "budget" || result.Total == 0 {
		return verifyExit(3)
	}
	return nil
}
