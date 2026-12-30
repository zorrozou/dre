package main

import (
	"context"
	"encoding/json"
	"flag"

	"github.com/zorrozou/dre/pkg/dre"
)

func zipContent(ctx context.Context, fs *flag.FlagSet, parse func() error, enc *json.Encoder) error {
	var opt dre.ZIPOptions
	path := fs.String("plan", "", "original approved recovery plan")
	approval := fs.String("approve", "", "original reviewed plan ID")
	fs.StringVar(&opt.Snapshot, "snapshot", "", "checkpoint checksum from query --stats")
	fs.StringVar(&opt.CandidateID, "candidate", "", "one complete delivered zip-entry ID")
	fs.Int64Var(&opt.MaxRecord, "max-record", 0, "positive raw receipt byte limit, at most 64 MiB")
	fs.Int64Var(&opt.MaxExpanded, "max-expanded", 0, "positive content byte limit, at most 64 MiB")
	fs.BoolVar(&opt.IncludeData, "include-data", false, "include verified payload in JSON as data_base64 (may expose private contents)")
	if err := parse(); err != nil {
		return err
	}
	if *path == "" || *approval == "" || opt.CandidateID == "" || opt.Snapshot == "" {
		return dre.ErrGrant
	}
	if opt.MaxRecord <= 0 || opt.MaxExpanded <= 0 || opt.MaxRecord > dre.MaxZIPEntryBytes || opt.MaxExpanded > dre.MaxZIPEntryBytes {
		return dre.ErrRange
	}
	p, e := readSpec[dre.PlanSpec](*path)
	if e != nil {
		return e
	}
	result, e := dre.ZIPContent(ctx, p, dre.Grant{PlanID: *approval}, opt)
	if e != nil {
		return e
	}
	return enc.Encode(result)
}
