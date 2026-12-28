package main

import (
	"context"
	"encoding/json"
	"flag"
	"strings"

	"github.com/zorrozou/dre/pkg/dre"
)

func versions(ctx context.Context, fs *flag.FlagSet, parse func() error, enc *json.Encoder) error {
	var q dre.VersionQuery
	work := fs.String("work", "", "trusted job directory")
	fs.Func("job", "completed filesystem job ID, optionally pinned as ID@CHECKSUM (repeatable)", func(s string) error {
		id, seal, pinned := strings.Cut(s, "@")
		if pinned && seal == "" || len(q.Jobs) >= dre.MaxVersionJobs {
			return dre.ErrRange
		}
		q.Jobs = append(q.Jobs, dre.VersionRef{JobID: id, Snapshot: seal})
		return nil
	})
	fs.Func("path", "exact confirmed relative path (repeatable)", func(path string) error {
		if len(q.Paths) >= dre.MaxVersionPaths {
			return dre.ErrRange
		}
		q.Paths = append(q.Paths, path)
		return nil
	})
	exact := func(flagName, help string, target *string) {
		fs.Func(flagName, help, func(value string) error {
			if *target != "" || value == "" {
				return dre.ErrRange
			}
			*target = value
			return nil
		})
	}
	exact("object", "exact object ID from the file key", &q.Object)
	exact("volume", "exact file key volume ID (requires --object)", &q.Volume)
	exact("generation", "exact generation (requires --object)", &q.Generation)
	exact("driver", "exact filesystem driver", &q.Driver)
	fs.Func("stream", "exact stream name, empty selects unnamed only", func(name string) error {
		if q.Stream != nil {
			return dre.ErrRange
		}
		q.Stream = &name
		return nil
	})
	fs.Func("status", "object status: live, deleted or historical", func(s string) error {
		if q.Status != "" || s == "" {
			return dre.ErrRange
		}
		q.Status = s
		return nil
	})
	fs.BoolVar(&q.Summary, "summary", false, "return counts only")
	fs.IntVar(&q.Limit, "limit", 0, "page size (default 16, maximum 64)")
	fs.IntVar(&q.Offset, "offset", 0, "first row")
	if e := parse(); e != nil {
		return e
	}
	var conflict bool
	fs.Visit(func(f *flag.Flag) {
		if q.Summary && (f.Name == "offset" || f.Name == "limit") {
			conflict = true
		}
	})
	if conflict {
		return dre.ErrRange
	}
	result, e := dre.QueryVersions(ctx, *work, q)
	if e != nil {
		return e
	}
	return enc.Encode(result)
}
