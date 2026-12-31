package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"io"

	"github.com/zorrozou/dre/pkg/dre"
)

// Keep the search term out of process arguments, reports and errors.
// Read one UTF-8 line with an optional LF or CRLF terminator.
func workbookTerm(in io.Reader) (string, error) {
	if in == nil {
		return "", dre.ErrRange
	}
	data, e := io.ReadAll(io.LimitReader(in, dre.MaxWorkbookText+3))
	if e != nil {
		return "", dre.ErrRange
	}
	if len(data) > 0 && data[len(data)-1] == '\n' {
		data = data[:len(data)-1]
		if len(data) > 0 && data[len(data)-1] == '\r' {
			data = data[:len(data)-1]
		}
	}
	if bytes.ContainsAny(data, "\r\n") {
		return "", dre.ErrRange
	}
	q := dre.WorkbookQuery{Text: string(data), Limit: 1}
	if !q.Valid() {
		return "", dre.ErrRange
	}
	return q.Text, nil
}

func findWorkbook(ctx context.Context, fs *flag.FlagSet, parse func() error, enc *json.Encoder, in io.Reader) error {
	var opt dre.WorkbookOptions
	path := fs.String("plan", "", "approved recovery plan")
	approved := fs.String("approve", "", "original reviewed plan ID")
	fs.StringVar(&opt.Snapshot, "snapshot", "", "current job checksum from query --stats")
	fs.StringVar(&opt.CandidateID, "candidate", "", "one whole delivered workbook ID")
	fs.Int64Var(&opt.MaxRecord, "max-record", 0, "positive raw receipt cap, at most 64 MiB")
	fs.Int64Var(&opt.MaxExpanded, "max-expanded", 0, "positive ZIP expansion cap, at most 64 MiB")
	fs.IntVar(&opt.Query.Limit, "limit", 0, "maximum number of positions to return, 1..256")
	fs.BoolVar(&opt.Query.Contains, "contains", false, "match a case-sensitive literal substring within one cell")
	stdin := fs.Bool("text-stdin", false, "read one literal text line from standard input, up to 1024 UTF-8 bytes")
	if e := parse(); e != nil {
		return e
	}
	if !*stdin || *path == "" || *approved == "" || opt.CandidateID == "" || opt.Snapshot == "" {
		return dre.ErrGrant
	}
	if opt.Query.Limit < 1 || opt.Query.Limit > dre.MaxWorkbookHits || opt.MaxRecord < 1 || opt.MaxRecord > dre.MaxWorkbookBytes || opt.MaxExpanded < 1 || opt.MaxExpanded > dre.MaxWorkbookBytes {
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
	result, e := dre.FindWorkbook(ctx, plan, dre.Grant{PlanID: *approved}, opt)
	if e != nil {
		return e
	}
	enc.SetIndent("", "")
	return enc.Encode(result)
}
