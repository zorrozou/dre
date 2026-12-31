package main

import (
	"context"
	"encoding/json"
	"flag"
	"strings"

	"github.com/zorrozou/dre/pkg/dre"
)

func runCatalog(ctx context.Context, fs *flag.FlagSet, parse func() error, enc *json.Encoder) error {
	work := fs.String("work", "", "trusted job directory")
	build := fs.Bool("build", false, "write an immutable historical catalog in the work directory")
	var job dre.CatalogBuild
	var q dre.CatalogQuery
	fs.Int64Var(&job.MaxWrite, "max-write", 0, "required build budget in bytes, including sort runs")
	fs.Func("job", "finished delivery ID or ID@CHECKSUM (repeatable)", func(s string) error {
		id, pin, pinned := strings.Cut(s, "@")
		if pinned && pin == "" || len(job.Jobs) >= dre.MaxCatalogJobs {
			return dre.ErrRange
		}
		job.Jobs = append(job.Jobs, dre.VersionRef{JobID: id, Snapshot: pin})
		return nil
	})
	exact := func(name, help string, dst *string) {
		fs.Func(name, help, func(s string) error {
			if s == "" || *dst != "" {
				return dre.ErrRange
			}
			*dst = s
			return nil
		})
	}
	exact("id", "catalog ID returned by --build", &q.ID)
	exact("sha256", "find whole content with this SHA-256", &q.SHA256)
	fs.BoolVar(&q.Summary, "summary", false, "read the pinned manifest only")
	fs.BoolVar(&q.Check, "check", false, "verify all index pages and counts, without reading delivered files")
	fs.BoolVar(&q.Sources, "sources", false, "show the ordered list of input checkpoints")
	fs.BoolVar(&q.Copies, "copies", false, "show individual locations of the requested digest")
	fs.IntVar(&q.Offset, "offset", 0, "first group, source or copy")
	fs.IntVar(&q.Limit, "limit", 0, "rows per page (default 64, maximum 256)")
	if err := parse(); err != nil {
		return err
	}
	var invalid bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "work":
		case "build", "job", "max-write":
			if !*build {
				invalid = true
			}
		default:
			if *build {
				invalid = true
			}
			if (q.Check || q.Summary) && (f.Name == "offset" || f.Name == "limit") {
				invalid = true
			}
			if f.Name == "limit" && q.Limit <= 0 {
				invalid = true
			}
		}
	})
	if invalid {
		return dre.ErrRange
	}
	if *build {
		r, err := dre.BuildCatalog(ctx, *work, job)
		if err != nil {
			return err
		}
		return enc.Encode(r)
	}
	r, err := dre.QueryCatalog(ctx, *work, q)
	if err != nil {
		return err
	}
	return enc.Encode(r)
}
