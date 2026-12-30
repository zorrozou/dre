package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strconv"

	"github.com/zorrozou/dre/pkg/dre"
)

// The only input is a pre-acquired sample. Do not resolve paths,
// follow pointers or open work and output directories.
func ext4Record(ctx context.Context, fs *flag.FlagSet, parse func() error, enc *json.Encoder, in io.Reader) error {
	var opts dre.Ext4RecordOptions
	var coords recordCoordinates
	coords.flags(fs)
	raw := fs.Bool("raw-linux", false, "decode only the supplied record, assuming a Linux layout")
	classic := fs.Bool("assume-classic", false, "interpret 15 raw words under a classic pointer assumption")
	fs.Func("inode", "original inode number in decimal", func(s string) error {
		n, e := strconv.ParseUint(s, 10, 32)
		if e != nil || n == 0 || opts.Number != 0 {
			return dre.ErrRange
		}
		opts.Number = n
		return nil
	})
	fs.BoolVar(&opts.IncludeLive, "include-live", false, "allow metadata of possibly allocated files")
	fs.BoolVar(&opts.AllowUnchecked, "allow-unchecked", false, "allow absence of stored record checksums")
	fs.BoolVar(&opts.Map, "inode-map", false, "show address declarations without following them")
	fs.BoolVar(&opts.Details, "inode-details", false, "decode Linux inode metadata")
	var pin string
	fs.Func("sample-sha256", "digest of the exact input bytes", func(s string) error {
		if pin != "" || len(s) != 64 {
			return dre.ErrIdentity
		}
		decoded, e := hex.DecodeString(s)
		if e != nil {
			return dre.ErrIdentity
		}
		pin = hex.EncodeToString(decoded)
		return nil
	})
	if e := parse(); e != nil {
		return e
	}
	if !opts.IncludeLive {
		return dre.ErrGrant
	}
	window, e := coords.window(*raw, opts.Number)
	if e != nil {
		return e
	}
	if *raw && opts.AllowUnchecked || *classic && (!*raw || !opts.Map) {
		return dre.ErrRange
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	lo, maxSample := 1024+128, int64(1024+65536)
	if *raw {
		lo, maxSample = 128, 65536
		if window != nil {
			maxSample = dre.MaxExt4RecordWindow
		}
	}
	b, e := io.ReadAll(io.LimitReader(in, maxSample+1))
	if e != nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	if len(b) < lo || int64(len(b)) > maxSample {
		return dre.ErrRange
	}
	if pin != "" && fmt.Sprintf("%x", sha256.Sum256(b)) != pin {
		return dre.ErrIdentity
	}
	if *raw {
		selection := dre.RawExt4RecordOptions{IncludeLive: opts.IncludeLive, Details: opts.Details, Map: opts.Map, AssumeClassic: *classic}
		if window != nil {
			report, e := dre.DecodeExt4Window(b, *window, selection)
			if e != nil {
				return e
			}
			return enc.Encode(report)
		}
		report, e := dre.DecodeRawExt4Record(b, selection)
		if e != nil {
			return e
		}
		return enc.Encode(report)
	}
	report, e := dre.DecodeExt4Record(b[:1024], b[1024:], opts)
	if e != nil {
		return e
	}
	return enc.Encode(report)
}
