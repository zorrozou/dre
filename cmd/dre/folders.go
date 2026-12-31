package main

import (
	"context"
	"encoding/json"
	"flag"

	"github.com/zorrozou/dre/pkg/dre"
)

func folders(ctx context.Context, fs *flag.FlagSet, parse func() error, enc *json.Encoder) error {
	var q dre.FolderQuery
	fs.Func("directory", "exact confirmed relative directory (default root)", func(s string) error {
		if q.Directory != "" || s == "" {
			return dre.ErrRange
		}
		q.Directory = s
		return nil
	})
	fs.BoolVar(&q.BySize, "by-size", false, "sort by descending whole bytes, then name")
	var base dre.InventoryQuery
	work, err := deliveryArgs(fs, parse, &base)
	if err != nil {
		return err
	}
	q.Jobs, q.Token, q.Summary, q.Offset, q.Limit = base.Jobs, base.Token, base.Summary, base.Offset, base.Limit
	result, err := dre.QueryFolders(ctx, work, q)
	if err != nil {
		return err
	}
	return enc.Encode(result)
}
