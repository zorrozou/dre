package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"

	"github.com/zorrozou/dre/pkg/dre"
)

type result struct {
	OS     string
	Arch   string
	Go     string
	SHA256 string
	Cases  []observation
}
type observation struct {
	Driver, Version                        string
	Loss                                   bool
	Candidates, Delivered, NameDifferences int
	Written                                int64
}

func main() {
	storage := flag.Bool("storage", false, "sealed storage replay suite instead of FS05")
	path := flag.String("bundle", "", "synthetic archive")
	pin := flag.String("sha256", "", "independently recorded digest")
	work := flag.String("work", "", "existing private lab directory")
	flag.Parse()
	if flag.NArg() != 0 || *work == "" || *path == "" || *pin == "" {
		flag.Usage()
		os.Exit(2)
	}
	var result any
	var err error
	if *storage {
		result, err = checkStorage(context.Background(), *path, *pin, *work)
	} else {
		result, err = check(context.Background(), *path, *pin, *work)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err = json.NewEncoder(os.Stdout).Encode(result); err != nil {
		os.Exit(1)
	}
}

func check(ctx context.Context, path, pin, work string) (result, error) {
	res := result{OS: runtime.GOOS, Arch: runtime.GOARCH, Go: runtime.Version(), SHA256: pin}
	work, err := filepath.Abs(work)
	if err != nil {
		return res, err
	}
	s, err := os.Lstat(work)
	if err != nil || !s.IsDir() {
		return res, errors.New("invalid private workspace")
	}
	f, n, err := sealedFile(path, pin, 128<<20)
	if err != nil {
		return res, err
	}
	defer f.Close()
	z, err := zip.NewReader(f, n)
	if err != nil {
		return res, err
	}
	cases, files, err := decode(z)
	if err != nil {
		return res, err
	}
	for _, c := range cases {
		if err = ctx.Err(); err != nil {
			return res, err
		}
		if err = exercise(ctx, work, files, c, &res); err != nil {
			return res, fmt.Errorf("%s: %w", c.Driver, err)
		}
	}
	return res, nil
}

func exercise(ctx context.Context, work string, files entries, c sample, res *result) (err error) {
	home, e := os.MkdirTemp(work, "fs05-")
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, os.RemoveAll(home)) }()
	st := dre.Storage{Target: "data"}
	for i, m := range c.Members {
		path := filepath.Join(home, "image-"+strconv.Itoa(i))
		if e = unpack(files[entry(c.Driver, i)], m, path); e != nil {
			return e
		}
		st.Members = append(st.Members, dre.MemberSpec{ID: m.ID, Path: path, Role: m.Role})
		if m.Role != "" {
			st.Attachments = append(st.Attachments, dre.Binding{ID: m.ID, Role: m.Role, View: m.ID})
		}
	}
	for _, partial := range []bool{false, true} {
		q := dre.Request{Drivers: []string{c.Driver}, IncludeLive: true, PortableNames: !partial, Storage: &st}
		want := c.Full
		if partial {
			want = c.Loss
			for i := range st.Members {
				st.Members[i].Gaps = c.Members[i].Gaps
			}
			q.AllowPartial = true
			q.Directory = c.Directory
			q.CandidateIDs = c.IDs
		}
		q.Work = filepath.Join(home, "work-"+strconv.FormatBool(partial))
		q.Output = filepath.Join(home, "out-"+strconv.FormatBool(partial))
		for _, dir := range []string{q.Work, q.Output} {
			if e = os.Mkdir(dir, 0700); e != nil {
				return e
			}
		}
		got, e := execute(ctx, q, want)
		if e != nil {
			return fmt.Errorf("partial=%t: %w", partial, e)
		}
		res.Cases = append(res.Cases, got)
	}
	for i, m := range st.Members {
		f, _, e := sealedFile(m.Path, c.Members[i].SHA256, c.Members[i].Size)
		if e != nil {
			return e
		}
		if e = f.Close(); e != nil {
			return e
		}
	}
	return nil
}

func execute(ctx context.Context, q dre.Request, w reference) (observation, error) {
	var o observation
	p, e := dre.Plan(q)
	if e != nil {
		return o, e
	}
	if p.Algorithm != w.Algorithm || len(p.Filesystems) != 1 || len(w.Drivers) != 1 || p.Filesystems[0].Name != w.Drivers[0].Name || p.Filesystems[0].Version != w.Drivers[0].Version {
		return o, errors.New("algorithm or driver version")
	}
	if q.Drivers[0] == "jffs2" {
		if e = bindFlash(&w, p); e != nil {
			return o, e
		}
	}
	g := dre.Grant{PlanID: p.ID}
	a, e := dre.Run(ctx, p, g)
	if e != nil {
		return o, e
	}
	diff, e := compare(a, w)
	if e != nil {
		return o, e
	}
	r, e := dre.Resume(ctx, p, g)
	if e != nil {
		return o, e
	}
	if _, e = compare(r, w); e != nil || !slices.Equal(a.Receipts, r.Receipts) {
		return o, errors.New("resume difference")
	}
	d, e := dre.Diagnose(ctx, q.Work, p.ID, "")
	if e != nil {
		return o, e
	}
	if !d.Finished || d.OutputFiles != len(w.Receipts) || d.Written != w.Written {
		return o, errors.New("delivery counts")
	}
	v, e := dre.Verify(ctx, p, g, dre.VerifyOptions{Snapshot: d.Snapshot})
	if e != nil {
		return o, e
	}
	if !v.AllVerified || v.Total != len(w.Receipts) || v.Matched != len(w.Receipts) || v.MatchedBytes != w.Written {
		return o, errors.New("output bytes")
	}
	return observation{Driver: q.Drivers[0], Version: p.Filesystems[0].Version, Loss: q.AllowPartial,
		Candidates: len(a.Candidates), Delivered: len(a.Receipts), NameDifferences: diff, Written: a.Summary.Written}, nil
}

func compare(r dre.Report, w reference) (int, error) {
	if r.Summary.Status != w.Status || r.Summary.Written != w.Written || r.Summary.Delivered != len(w.Receipts) || len(r.Receipts) != len(w.Receipts) || len(r.Candidates) != len(w.Candidates) {
		return 0, errors.New("summary or counts")
	}
	for i, c := range r.Candidates {
		// Compare every public field using the wire format. An empty optional
		// list is omitted on the CLI and decodes as nil in the reference.
		a, e := json.Marshal(c)
		if e != nil {
			return 0, e
		}
		b, e := json.Marshal(w.Candidates[i])
		if e != nil {
			return 0, e
		}
		if !bytes.Equal(a, b) {
			var x, y map[string]json.RawMessage
			if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
				return 0, fmt.Errorf("candidate %d encoding", i)
			}
			for k, v := range x {
				if !bytes.Equal(v, y[k]) {
					return 0, fmt.Errorf("candidate %d field %s", i, k)
				}
			}
			return 0, fmt.Errorf("candidate %d field absent", i)
		}
	}
	diff := 0
	for i, v := range r.Receipts {
		want := w.Receipts[i]
		if v.File != want.File {
			diff++
		}
		want.File = v.File
		if !v.Verified || v != want {
			return 0, fmt.Errorf("receipt %d", i)
		}
	}
	return diff, nil
}
