package main

import (
	"context"
	"encoding/json"
	"flag"
	"strings"

	"github.com/zorrozou/dre/pkg/dre"
)

func inventory(ctx context.Context, fs *flag.FlagSet, parse func() error, enc *json.Encoder) error {
	var q dre.InventoryQuery
	work := fs.String("work", "", "trusted job directory")
	fs.Func("job", "finished delivery ID or ID@CHECKSUM (repeatable)", func(s string) error {
		id, seal, pinned := strings.Cut(s, "@")
		if pinned && seal == "" || len(q.Jobs) >= dre.MaxInventoryJobs {
			return dre.ErrRange
		}
		q.Jobs = append(q.Jobs, dre.VersionRef{JobID: id, Snapshot: seal})
		return nil
	})
	fs.Func("token", "pin the ordered input and filter across pages", func(s string) error {
		if s == "" || q.Token != "" {
			return dre.ErrRange
		}
		q.Token = s
		return nil
	})
	fs.BoolVar(&q.DuplicatesOnly, "duplicates-only", false, "show repeated whole contents only, preserving totals")
	fs.BoolVar(&q.Summary, "summary", false, "return counts and snapshot pins only")
	fs.IntVar(&q.Limit, "limit", 0, "whole-content groups per page (default 64, maximum 256)")
	fs.IntVar(&q.Offset, "offset", 0, "first group, positive offsets require --token")
	if err := parse(); err != nil {
		return err
	}
	var page, bad bool
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "limit" || f.Name == "offset" {
			page = true
		}
		if f.Name == "limit" && q.Limit <= 0 {
			bad = true
		}
	})
	if bad || q.Summary && page {
		return dre.ErrRange
	}
	result, err := dre.QueryInventory(ctx, *work, q)
	if err != nil {
		return err
	}
	return enc.Encode(result)
}
