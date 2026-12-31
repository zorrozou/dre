// Command dre is a JSON-first adapter for the public DRE library.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/zorrozou/dre/internal/manifest"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"

	"github.com/zorrozou/dre/pkg/dre"
)

const usage = `dre · Data Recovery Engine (experimental)
  dre capabilities [--details]
  dre selftest [--work DIR]
  dre plan --device NODE --work DIR --output DIR [--driver NAME] [--partition N]  (Linux, read-only, offline)
  dre plan --source IMAGE --work DIR --output DIR [--max-checkpoint-bytes N] [--read START:LENGTH] [--gap START:LENGTH] [--allow-partial [--join-fragments]] [--layout | --find-volumes | --partition N]
  dre plan --source IMAGE --work DIR --driver FORMAT [--blocksize N] [--scan-block N | --scan-from N --scan-to N --limit N] [--min-size N] [--max-size N] [--max-file-blocks N] [--max-stream-blocks N] [--max-footer-search-blocks N] [--max-scan-seconds S] [--scan-workers N] [--scan-shards N | --scan-with-hash] [--save-index [--track-batches] | --refresh-index KEY] [--min-grade GRADE] [--min-conf N] [--report-only | --output DIR]
  dre plan --source IMAGE --work DIR --driver FS --probe-block-sizes BYTES,...
  dre plan --source IMAGE --work DIR --driver FS --probe-backups
  dre plan --source IMAGE --work DIR --output DIR --driver ext4 --method journal --method aggressive [--dedup | --no-dedup] [--scan-allocated] [--allow-partial]
  dre plan --source IMAGE --work DIR --driver ext4 --method replay-points --list-only
  dre plan --source IMAGE --work DIR --output DIR --driver ext4 --method replay-journal --replay-at COMMIT
  dre plan --source IMAGE --work DIR --output DIR --driver ext4 --method journal --expect-extent-sha256 INODE:GENERATION:SIZE:HEX
  dre plan --source IMAGE --work DIR --driver ext4 --method prior-journal --prior-volume UUID --current-driver FS --list-only
  dre plan --source IMAGE --work DIR --driver NAME --report-only [--allow-partial] [--trim]
  dre plan --source IMAGE --work DIR --driver NAME --output DIR [--trim | --no-trim] [--jobs N] [--portable-names]
  dre plan --source IMAGE --work DIR --driver NAME --allow-partial [--max-write N] [--max-payload N] --copy-to-limit [--output DIR | --report-only]
  dre plan --source IMAGE --work DIR --rule RULE.json [--report-only | --output DIR --allow-partial]
  dre plan --source IMAGE --work DIR --driver FS --stream-rule RULE.json [--report-only | --output DIR]
  dre plan --source IMAGE --work DIR --driver FORMAT (--report-only | --output DIR) [--save-index | --from-index KEY]
  dre plan --source IMAGE --work DIR --driver FS --driver FORMAT (--report-only | --output DIR) [--free-carves-only] [--save-index | --from-index KEY]
  dre plan --source IMAGE --work DIR --driver xfs --method v4-free --driver FORMAT --free-carves-only --scan-confirmed-free [--scan-workers N] (--report-only | --output DIR)
  dre plan --source IMAGE --work DIR --driver (ext4|ntfs|xfs) --driver FORMAT --free-carves-only --scan-confirmed-free [--scan-workers N] (--report-only | --output DIR)
  dre plan --source IMAGE --work DIR --driver FORMAT [--driver FS] --from-index KEY --candidate ID [--candidate ID ...] (--report-only | --output DIR)
  dre plan --source IMAGE --work DIR --driver FS --list-only [--save-index] [--include-live]
  dre plan --source IMAGE --work DIR --output DIR --driver FS [--check-stream FORMAT] [--save-index | --from-index KEY] [--object ID | --candidate ID]
  dre compose --plan INSPECTION.json --list [--limit N] [--offset N --snapshot HEX]
  dre compose --plan MD_INSPECTION.json --array UUID [--array UUID ...]
  dre compose --plan MD_INSPECTION.json --array UUID --missing-slot N [--missing-slot N ...]
  dre compose --plan LVM_INSPECTION.json --vg-digest HEX --lv NAME
  dre plan --storage MEMBERS.json --work DIR --output DIR --inspect-md [--member-partitions [--sector-size N]]
  dre plan --source IMAGE --work DIR --output DIR --driver FS --inspect-directories [--include-live-directories | --include-live] [--directory-history [--directory-file-history] | --method NAME]
  dre plan --source IMAGE --work DIR --driver ext4 [--inspect-geometry] [--inspect-inode NUMBER ...] [--include-live] [--inode-details] [--inode-map]
  dre plan --storage MEMBERS.json --work DIR --output DIR --inspect-lvm [--member-partitions [--sector-size N]] [--lvm-history] [--lvm-backup INPUT_ID]
  dre plan --storage GRAPH.json --work DIR --output DIR [--read START:LENGTH] [--driver NAME] [--member-sha256 ID=HEX] [--verify-capture] [--source-read-bps N] [--member-read-bps ID=N]
  dre run --plan FILE --approve PLAN_ID
  dre resume --plan FILE --approve PLAN_ID
  dre query --work DIR --job PLAN_ID [--summary | --stats]
  dre query --work DIR --job PLAN_ID --receipt-sha256 HEX [--limit N] [--offset N --snapshot CHECKSUM]
  dre query --work DIR --job PLAN_ID --jsonl [--selected-only] [--driver NAME] [--grade NAME] [--offset N] [--limit N] [--snapshot CHECKSUM]
  dre query --work DIR --job CURRENT_ID --compare PRIOR_ID [--summary | --offset N --limit N]
  dre query --work DIR --job PLAN_ID --directory-entry INDEX --snapshot CHECKSUM
  dre query --work DIR --job PLAN_ID --directory-entries I,J,... --snapshot CHECKSUM
  dre query --work DIR --job PLAN_ID --directory-coverage [--snapshot CHECKSUM] [--limit N [--offset GROUPS]] [--hint-... as below]
  dre query --work DIR --job PLAN_ID --directory-tree [--with-snapshot | --snapshot CHECKSUM] [--summary | --offset N --limit N]
            [--hint-name NAME | --hint-name-hex HEX | --hint-name-contains TEXT]
            [--hint-folder-contains TEXT] [--hint-object ID] [--hint-parent ID]
            [--hint-under ID] [--hint-chain rooted|gapped|detached]
            [--hint-gap-of INDEX | --hint-gap-target TARGET --hint-gap-reason REASON --hint-gap-object ID (requires --snapshot)]
            [--hint-kind KIND] [--hint-state STATE] [--hint-name-source ORIGIN] [--hint-evidence TYPE]
  dre query --work DIR --job PLAN_ID --tree [--directory PATH | --unplaced] [--driver NAME] [--object ID] [--offset N] [--limit N]
  dre explain --work DIR --job PLAN_ID --candidate ID
  dre catalog --work DIR --build --max-write N --job ID[@CHECKSUM] [--job ...]
  dre catalog --work DIR --id CATALOG_ID [--summary | --check | --sources | --sha256 HEX [--copies]] [--offset N --limit N]
  dre folders --work DIR --job ID[@CHECKSUM] [--job ...] [--directory PATH] [--by-size] [--token CHECKSUM] [--summary | --limit N --offset N]
  dre inventory --work DIR --job ID[@CHECKSUM] [--job ...] [--duplicates-only] [--token CHECKSUM] [--summary | --limit N --offset N]
  dre versions --work DIR --job ID[@CHECKSUM] [--job ...] (--path PATH [--path ...] | --object ID [--volume ID] [--generation ID] [--path PATH ...]) [--driver NAME] [--stream NAME] [--status live|deleted|historical] [--summary | [--brief] [--offset N --limit N]]
  dre versions --work DIR --job ID[@CHECKSUM] [--job ...] [--directory PATH] [--folder-contains TEXT] [--name NAME | --contains TEXT | --suffix ENDING] [--ignore-case] [--min-size N] [--max-size N] [--driver NAME] [--stream NAME] [--status STATUS] [--summary | [--brief] [--offset N --limit N]]
  dre diagnose --work DIR --job PLAN_ID [--snapshot CHECKSUM]
  dre ext4-record --raw-linux --include-live --window-start N --inode-size N (--byte-offset N | --inode N --block-size N --inodes-per-group N --inode-table-block N [--group N]) < fragment.bin
  dre ext4-record --raw-linux --include-live [--inode-details] [--inode-map [--assume-classic]] [--sample-sha256 HEX] < record.bin
  dre ext4-record --inode N --include-live [--inode-details] [--inode-map] [--allow-unchecked] [--sample-sha256 HEX] < sample.bin
  dre workbook-batch --plan FILE --approve PLAN_ID --snapshot CHECKSUM --candidate ID [--candidate ID ...] --max-read N --max-expanded N --limit N --text-stdin [--contains]
  dre workbook-find --plan FILE --approve PLAN_ID --snapshot CHECKSUM --candidate ID --max-record N --max-expanded N --limit N --text-stdin [--contains]
  dre zip-content --plan FILE --approve PLAN_ID --snapshot CHECKSUM --candidate ID --max-record N --max-expanded N [--include-data]
  dre verify --plan FILE --approve PLAN_ID --snapshot CHECKSUM [--offset N --limit N --max-bytes N --details]
  dre preview --plan FILE --approve PLAN_ID --snapshot CHECKSUM --take ID@START:LENGTH [--take ...]
Input: a regular image or explicit storage mapping. Work and output: separate, existing directories.
Plans and reports are JSON. Use 'dre plan -h' for budgets and other options.`

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if err := execute(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		if code, ok := err.(verifyExit); ok {
			os.Exit(int(code))
		}
		if code, ok := err.(probeExit); ok {
			os.Exit(int(code))
		}
		if reason := dre.StorageStopCode(err); reason != "" {
			fmt.Fprintln(os.Stderr, "dre:", reason)
		} else {
			fmt.Fprintln(os.Stderr, "dre:", err)
		}
		os.Exit(1)
	}
}
func parseSpan(s string) (dre.Span, error) {
	a, b, ok := strings.Cut(s, ":")
	off, e1 := strconv.ParseInt(a, 10, 64)
	n, e2 := strconv.ParseInt(b, 10, 64)
	w := dre.Span{Offset: off, Length: n}
	if !ok || e1 != nil || e2 != nil || !w.Valid() {
		return dre.Span{}, errors.New("expected START:LENGTH in bytes")
	}
	return w, nil
}
func readSpec[T any](path string) (T, error) {
	var p T
	before, err := os.Lstat(path)
	if err != nil {
		return p, err
	}
	if !before.Mode().IsRegular() || before.Size() > 2<<20 {
		return p, dre.ErrUnsafe
	}
	file, err := os.Open(path)
	if err != nil {
		return p, err
	}
	defer file.Close()
	fi, err := file.Stat()
	if err != nil {
		return p, err
	}
	if !os.SameFile(before, fi) || !fi.Mode().IsRegular() || fi.Size() > 2<<20 {
		return p, errors.New("expected a regular JSON file up to 2 MiB")
	}
	b, err := io.ReadAll(io.LimitReader(file, (2<<20)+1))
	if err != nil {
		return p, err
	}
	if int64(len(b)) != fi.Size() {
		return p, dre.ErrIdentity
	}
	if err := manifest.Decode(b, &p); err != nil {
		return p, err
	}
	return p, nil
}
func execute(ctx context.Context, args []string, out, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	command := args[0]
	fs := flag.NewFlagSet("dre "+command, flag.ContinueOnError)
	fs.SetOutput(stderr)
	parse := func() error {
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return errors.New("unexpected positional arguments")
		}
		return nil
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	switch command {
	case "-h", "--help", "help":
		_, e := fmt.Fprintln(out, usage)
		return e
	case "catalog":
		return runCatalog(ctx, fs, parse, enc)
	case "folders":
		return folders(ctx, fs, parse, enc)
	case "inventory":
		return inventory(ctx, fs, parse, enc)
	case "versions":
		return versions(ctx, fs, parse, enc)
	case "selftest":
		work := fs.String("work", "", "optional trusted scratch directory for an isolated synthetic job")
		if e := parse(); e != nil {
			return e
		}
		var result dre.SelfTestReport
		var e error
		if fs.NFlag() != 0 {
			if *work == "" {
				return dre.ErrGrant
			}
			result, e = dre.SelfTestIn(ctx, *work)
		} else {
			result, e = dre.SelfTest(ctx)
		}
		if err := enc.Encode(result); err != nil {
			return err
		}
		return e
	case "capabilities":
		details := fs.Bool("details", false, "include per-driver versions, interfaces and declared recovery modes")
		if err := parse(); err != nil {
			return err
		}
		var profiles []dre.DriverInfo
		if *details {
			var err error
			profiles, err = dre.Describe()
			if err != nil {
				return err
			}
		}
		return enc.Encode(struct {
			Schema    int              `json:"schema"`
			Algorithm string           `json:"algorithm"`
			Sources   []string         `json:"sources"`
			Drivers   []string         `json:"drivers"`
			Commands  []string         `json:"commands"`
			Profiles  []dre.DriverInfo `json:"profiles,omitempty"`
		}{dre.Schema, dre.Algorithm, dre.Sources(), dre.Drivers(), []string{"plan", "run", "resume", "query", "explain", "preview", "verify", "diagnose", "versions", "inventory", "folders", "catalog", "zip-content", "workbook-find", "workbook-batch", "ext4-record"}, profiles})
	case "plan":
		var q dre.Request
		var ruleFiles, streamFiles []string
		fs.Func("rule", "custom signature JSON for a tentative extent (repeatable)", func(s string) error { ruleFiles = append(ruleFiles, s); return nil })
		fs.Func("stream-rule", "custom signature JSON for logical body checks only (repeatable)", func(s string) error { streamFiles = append(streamFiles, s); return nil })
		rawMode := fs.Bool("carve-raw-fragments", false, "export every nonzero block in the selected area, including system and live data (alone unless drivers are selected)")
		blockSize := fs.Int64("blocksize", 0, "block size for raw fragments or start filtering, power of two from 512 to 65536 (default 4096)")
		var carve dre.CarveFilter
		oneBlock := fs.Int64("scan-block", 0, "select carved files starting in this block, relative to the granted view")
		fs.Int64Var(&carve.From, "scan-from", 0, "first allowed start block, inclusive")
		fs.Int64Var(&carve.To, "scan-to", 0, "exclusive end block for candidate starts (0 = view end)")
		fs.Int64Var(&carve.Limit, "limit", 0, "limit the number of consecutive start blocks (0 = no limit)")
		fs.Int64Var(&carve.MinSize, "min-size", 0, "minimum proposed length of a carved candidate, inclusive")
		fs.Int64Var(&carve.MaxSize, "max-size", 0, "maximum proposed length of a carved candidate, inclusive (0 = no maximum)")
		fs.Int64Var(&carve.MaxFileBlocks, "max-file-blocks", 0, "maximum logical output prefix in blocks, requires --allow-partial to deliver shortened files")
		fs.Int64Var(&carve.MaxStreamBlocks, "max-stream-blocks", 0, "forward validation window in blocks per stream")
		fs.Int64Var(&carve.MaxFooterSearchBlocks, "max-footer-search-blocks", 0, "validation window in blocks per start for trailer-based formats")
		fs.StringVar(&carve.MinGrade, "min-grade", "", "minimum evidence grade for carved files: partial, structured, verified")
		confidence := fs.Int("min-conf", 0, "minimum reference signature points (0-100); 0 displays known scores")
		prior := fs.String("prior-file", "", "inspect physical overlap with a pre-format file map in JSON, no export")
		fs.BoolVar(&q.DirectoryFileHistory, "directory-file-history", false, "also check deleted file names in adjacent journal commits (requires --directory-history)")
		fs.BoolVar(&q.DirectoryHistory, "directory-history", false, "also check committed historical evidence for missing directory names")
		fs.BoolVar(&q.InodeMap, "inode-map", false, "describe extent root slots or classic block pointers for authorized --inspect-inode records without reading through them")
		fs.BoolVar(&q.InodeDetails, "inode-details", false, "include owner IDs, time fields and usage for authorized --inspect-inode records")
		fs.BoolVar(&q.InspectGeometry, "inspect-geometry", false, "report filesystem geometry only or with --inspect-inode, no export")
		fs.Func("inspect-inode", "observe one inode number (repeatable, up to 128), no export", func(s string) error {
			n, err := strconv.ParseUint(s, 10, 64)
			if err != nil || n == 0 || len(q.InspectInodes) >= dre.MaxInodeRequests {
				return fmt.Errorf("expected up to %d distinct positive decimal inode numbers", dre.MaxInodeRequests)
			}
			q.InspectInodes = append(q.InspectInodes, n)
			return nil
		})
		fs.BoolVar(&q.IncludeLiveDirectories, "include-live-directories", false, "also report current directory names, not ordinary live file names, in a directory inspection")
		fs.BoolVar(&q.InspectDirectories, "inspect-directories", false, "inspect directory page evidence only, no export, takes one filesystem driver")
		fs.Func("inspect-allocation", "report allocation for member-relative START:LENGTH, requires one filesystem driver, no export", func(arg string) error {
			v, e := parseSpan(arg)
			if e == nil && !v.Valid() {
				return dre.ErrRange
			}
			q.InspectAllocation = v
			return e
		})
		fs.StringVar(&q.AllocationMember, "allocation-member", "", "member name for --inspect-allocation (default data)")
		fs.Func("allocation-bins", "summarize current --inspect-allocation in 1 to 256 address bins, without individual observations", func(arg string) error {
			n, e := strconv.ParseUint(arg, 10, 9)
			if e != nil || n < 1 || n > 256 || q.AllocationBins != 0 {
				return dre.ErrRange
			}
			q.AllocationBins = int(n)
			return nil
		})
		fs.BoolVar(&q.AllocationHistory, "allocation-history", false, "request available historical observations as well as current allocation")
		fs.BoolVar(&q.InspectLVM, "inspect-lvm", false, "inspect LVM2 PV labels and referenced metadata only, no recovery")
		fs.StringVar(&q.LVMBackup, "lvm-backup", "", "ID of a declared offline LVM2 backup input for --inspect-lvm")
		fs.BoolVar(&q.LVMHistory, "lvm-history", false, "also search verified LVM2 metadata areas for unreferenced text (requires --inspect-lvm)")
		fs.BoolVar(&q.MemberPartitions, "member-partitions", false, "inspect MD or LVM metadata in complete partitions of each granted disk")
		fs.BoolVar(&q.InspectMD, "inspect-md", false, "inspect Linux MD member metadata only, no recovery")
		storage := fs.String("storage", "", "JSON graph of images, explicit read-only devices and derived views")
		fs.BoolVar(&q.FindVolumes, "find-volumes", false, "inspect tables and search for volume starts, no recovery (optionally select a filesystem driver)")
		fs.BoolVar(&q.LayoutOnly, "layout", false, "inspect partition tables only, without scanning or exporting files")
		fs.Func("partition", "select an unambiguous one-based partition number (logical MBR starts at 5)", func(arg string) error {
			n, e := strconv.Atoi(arg)
			if e != nil || n <= 0 || q.Partition != 0 {
				return dre.ErrRange
			}
			q.Partition = n
			return nil
		})
		fs.BoolVar(&q.ProbeBackups, "probe-backups", false, "inventory independently checked volume headers, without opening files")
		fs.Func("probe-block-format", "evidence format for --probe-block-sizes (repeatable, ext4 default lucene)", func(name string) error {
			if name == "" || len(name) > 48 || len(q.ProbeBlockFormats) >= 16 {
				return dre.ErrRange
			}
			q.ProbeBlockFormats = append(q.ProbeBlockFormats, name)
			return nil
		})
		fs.Func("probe-block-sizes", "comma-separated historical sizes to check without recovery", func(raw string) error { return parseBlockSizes(raw, &q.ProbeBlockSizes) })
		chainFlags(fs, &q)
		fs.StringVar(&q.PriorVolume, "prior-volume", "", "historical volume identity, requires a reformatted-volume method")
		fs.StringVar(&q.CurrentDriver, "current-driver", "", "filesystem that now owns the same view, for allocation history")
		fs.Int64Var(&q.PriorBlockSize, "prior-block-size", 0, "historical block size in bytes, requires a prior-layout method")
		fs.Int64Var(&q.SectorSize, "sector-size", 0, "logical sector bytes for partitioning (512 or 4096, default GPT auto / MBR 512)")
		fs.BoolVar(&q.TrackBatches, "track-batches", false, "bind region fingerprints to a full signature index (requires --save-index)")
		fs.BoolVar(&q.SaveIndex, "save-index", false, "bind filesystem metadata or carving markers to this job and its source fingerprint")
		fs.Func("refresh-index", "build a new full signature index, reusing only positions from unchanged regions in a tracked index, optional scan-with-hash up to 2 TiB", func(s string) error {
			if s == "" || q.RefreshIndex != "" {
				return dre.ErrRange
			}
			q.RefreshIndex = s
			return nil
		})
		fs.Func("from-index", "reuse filesystem metadata or carving markers from this work root after checking sources", func(s string) error {
			if s == "" || q.FromIndex != "" {
				return dre.ErrRange
			}
			q.FromIndex = s
			return nil
		})
		fs.BoolVar(&q.Trim, "trim", false, "also write zero-trimmed copies of nonzero ordinary files or authorized fragments")
		noTrim := fs.Bool("no-trim", false, "keep original results only (default)")
		noDedup := fs.Bool("no-dedup", false, "retain repeated ext4 aggressive leaf data as separate fragments")
		dedup := fs.Bool("dedup", true, "suppress overlapping ext4 aggressive leaf data (default)")
		fs.BoolVar(&q.ScanAllocated, "scan-allocated", false, "use corroborated allocated ext4 extent pages as evidence for free fragments")
		fs.Int64Var(&q.PreviewBudget, "preview-budget", 0, "total bytes released by explicit preview calls for this report-only job (1 to 65536)")
		fs.BoolVar(&q.ReportOnly, "report-only", false, "validate content and estimate output, never create recovery files or take an output path")
		fs.BoolVar(&q.ListOnly, "list-only", false, "enumerate filesystem metadata, no content validation or export")
		fs.BoolVar(&q.VerifyCapture, "verify-capture", false, "authorize hashing every present physical member read window before assembly, in addition to the logical read scope")
		fs.Func("member-sha256", "verify a whole logical input before scanning (repeatable, data=HEX or attachment-ID=HEX)", func(s string) error {
			id, v, ok := strings.Cut(s, "=")
			if !ok || id == "" || v == "" {
				return errors.New("expected MEMBER=SHA256")
			}
			q.MemberSHA256 = append(q.MemberSHA256, dre.MemberDigest{ID: id, SHA256: v})
			return nil
		})
		fs.Func("check-stream", "report format observations within selected filesystem objects (repeatable, no additional files)", func(name string) error { q.StreamFormats = append(q.StreamFormats, name); return nil })
		fs.Func("expect-extent-sha256", "one deleted extent file, OBJECT:GENERATION:SIZE:SHA256", func(s string) error {
			p := strings.Split(s, ":")
			if q.ExpectedFile != nil || len(p) != 4 {
				return errors.New("expected one OBJECT:GENERATION:SIZE:SHA256")
			}
			size, e := strconv.ParseInt(p[2], 10, 64)
			if e != nil || size < 1 || strconv.FormatInt(size, 10) != p[2] {
				return errors.New("invalid expected size")
			}
			q.ExpectedFile = &dre.ExpectedFile{Object: p[0], Generation: p[1], Size: size, SHA256: p[3]}
			return nil
		})
		fs.Func("match-sha256", "only deliver complete objects matching a known SHA-256 (repeatable)", func(s string) error { q.MatchSHA256 = append(q.MatchSHA256, s); return nil })
		fs.Func("object", "filesystem object ID, all streams of one unambiguous version (repeatable)", func(id string) error { q.ObjectIDs = append(q.ObjectIDs, id); return nil })
		fs.Func("candidate", "exact candidate ID (repeatable, carving requires --from-index)", func(id string) error { q.CandidateIDs = append(q.CandidateIDs, id); return nil })
		fs.Func("replay-at", "exact committed journal sequence, inclusive (decimal)", func(s string) error {
			if s == "" || q.ReplayAt != "" {
				return errors.New("expected one replay sequence")
			}
			q.ReplayAt = s
			return nil
		})
		fs.Func("method", "filesystem method (repeatable, driver.method or just method with a single filesystem)", func(s string) error { q.Methods = append(q.Methods, s); return nil })
		fs.Func("driver", "enable a recovery driver (repeatable, defaults to lucene and gzip)", func(s string) error { q.Drivers = append(q.Drivers, s); return nil })
		fs.Int64Var(&q.MaxExpanded, "max-expanded", 0, "maximum expanded bytes per compressed stream, ZIP archive, PDF cross-reference chain or sum of compression units per file (default 256 MiB)")
		fs.StringVar(&q.Source, "source", "", "read-only regular image")
		var device string
		fs.Func("device", "offline kernel read-only block device (Linux amd64 or arm64)", func(v string) error {
			if v == "" || device != "" {
				return dre.ErrGrant
			}
			device = v
			return nil
		})
		fs.StringVar(&q.Work, "work", "", "private existing job root")
		fs.StringVar(&q.Output, "output", "", "separate existing output root (optional with --list-only)")
		fs.StringVar(&q.Directory, "directory", "", "restrict delivery to a relative directory with proven attribution")
		fs.BoolVar(&q.IncludeLive, "include-live", false, "include live files from selected filesystem drivers")
		fs.BoolVar(&q.ScanConfirmedFree, "scan-confirmed-free", false, "limit literal marker discovery to confirmed free runs, requiring --free-carves-only and an ordered allocation map, still checks the entire source identity")
		fs.BoolVar(&q.FreeCarvesOnly, "free-carves-only", false, "export carved ranges only when confirmed free and unclaimed by mapped files; normally searches all authorized bytes")
		fs.BoolVar(&q.OuterOnly, "outer-only", false, "report, without separately exporting, complete carved ranges inside another deliverable complete range")
		fs.BoolVar(&q.PortableNames, "portable-names", false, "add a confirmed basename to whole file outputs, retaining unique IDs")
		fs.BoolVar(&q.JoinFragments, "join-fragments", false, "combine adjacent readable ranges of the same partial candidate, requires --allow-partial")
		fs.BoolVar(&q.AllowPartial, "allow-partial", false, "export known fragments, including complete records before a lost archive ending")
		fs.IntVar(&q.Window, "window", 0, "read window in bytes (default 1 MiB)")
		fs.Int64Var(&q.HintBlockSize, "hint-block-size", 0, "translog-hint: legacy fragment width in bytes (default 4096, power of two 512..65536)")
		fs.Int64Var(&q.TextBlockSize, "text-block-size", 0, "text: bytes per block (default 4096, power of two 512..65536)")
		fs.IntVar(&q.TextMinScore, "text-min-score", 0, "text: minimum heuristic score (default 70, use 40 to include unclassified readable blocks)")
		fs.Int64Var(&q.MaxRecord, "max-record", 0, "maximum record size to inspect (default 256 MiB)")
		fs.Int64Var(&q.Budget.ScanSeconds, "max-scan-seconds", 0, "seconds per carving attempt for discovery and validation, 0 = unlimited")
		fs.IntVar(&q.Jobs, "jobs", 0, "output files to stage concurrently (1 to 32, default 1), finite input budgets force serial reads")
		fs.BoolVar(&q.ScanWithHash, "scan-with-hash", false, "find carving markers while fingerprinting the entire approved view; validation and export still read data")
		fs.IntVar(&q.ScanWorkers, "scan-workers", 0, "maximum signature workers, 0 or 1 = one per reader, up to 16")
		fs.IntVar(&q.ScanShards, "scan-shards", 0, "maximum parallel signature readers (0 or 1 = serial, up to 8). Timed, read-budgeted and block scans use one reader")
		fs.Int64Var(&q.Budget.ReadBytes, "max-read", 0, "cumulative source byte budget, 0 = unlimited")
		fs.Int64Var(&q.Budget.SourceReadBPS, "source-read-bps", 0, "requested bytes per second on each physical input, 0 = unlimited")
		fs.Func("member-read-bps", "limit one present storage member to ID=BYTES_PER_SECOND (repeatable)", func(s string) error {
			id, value, ok := strings.Cut(s, "=")
			n, e := strconv.ParseInt(value, 10, 64)
			if !ok || id == "" || e != nil || n < 1 {
				return errors.New("expected ID=BYTES_PER_SECOND with a positive integer")
			}
			q.MemberReadRates = append(q.MemberReadRates, dre.MemberReadRate{ID: id, BytesPerSecond: n})
			return nil
		})
		fs.BoolVar(&q.CopyToLimit, "copy-to-limit", false, "use positive --max-write or --max-payload for an ordered output prefix, requires --allow-partial")
		fs.Int64Var(&q.Budget.WriteBytes, "max-write", 0, "logical output byte budget including holes, 0 = unlimited")
		fs.Int64Var(&q.Budget.PayloadBytes, "max-payload", 0, "file data bytes excluding explicit holes, requires --copy-to-limit, 0 = disabled")
		fs.IntVar(&q.Budget.CheckpointBytes, "max-checkpoint-bytes", 0, "per-checkpoint bytes including referenced pages, 16777216 to 67108864")
		fs.IntVar(&q.Budget.Candidates, "max-candidates", 0, "maximum candidates (default 4096)")
		fs.Func("read", "allowed START:LENGTH in absolute bytes", func(arg string) error { v, e := parseSpan(arg); q.Read = v; return e })
		fs.Func("gap", "unavailable START:LENGTH in absolute bytes (repeatable)", func(arg string) error {
			s, e := parseSpan(arg)
			if e == nil {
				q.Gaps = append(q.Gaps, s)
			}
			return e
		})
		if err := parse(); err != nil {
			return err
		}
		if len(ruleFiles) > dre.MaxRules || len(streamFiles) > dre.MaxRules {
			return dre.ErrBudget
		}
		for _, group := range []struct {
			files []string
			rules *[]dre.FileRule
		}{{ruleFiles, &q.Rules}, {streamFiles, &q.StreamRules}} {
			for _, path := range group.files {
				rule, e := readSpec[dre.FileRule](path)
				if e != nil {
					return e
				}
				*group.rules = append(*group.rules, rule)
			}
		}
		used := map[string]bool{}
		fs.Visit(func(f *flag.Flag) { used[f.Name] = true })
		if device != "" {
			if used["source"] || used["storage"] {
				return errors.New("choose one of --device, --source or --storage")
			}
			q.Source, q.Device = device, true
		}
		if used["no-trim"] && used["trim"] {
			return errors.New("choose --trim or --no-trim")
		}
		if *noTrim {
			q.Trim = false
		}
		if used["no-dedup"] && used["dedup"] {
			return errors.New("choose --dedup or --no-dedup")
		}
		q.NoDedup = *noDedup || !*dedup
		supplied := used["blocksize"]
		many := used["scan-from"] || used["scan-to"] || used["limit"]
		if used["scan-block"] && many {
			return errors.New("choose one block or a start interval")
		}
		if used["scan-block"] {
			carve.From = *oneBlock
			carve.Limit = 1
		}
		if used["min-conf"] {
			carve.MinConfidence = confidence
		}
		if used["min-grade"] && carve.MinGrade == "" {
			return dre.ErrRange
		}
		if used["max-checkpoint-bytes"] && q.Budget.CheckpointBytes == 0 {
			return dre.ErrRange
		}
		if used["preview-budget"] && q.PreviewBudget <= 0 {
			return dre.ErrRange
		}
		if used["jobs"] && q.Jobs <= 0 {
			return errors.New("--jobs requires 1 to 32 workers")
		}
		if used["max-file-blocks"] && carve.MaxFileBlocks <= 0 {
			return dre.ErrRange
		}
		if used["max-stream-blocks"] && carve.MaxStreamBlocks <= 0 || used["max-footer-search-blocks"] && carve.MaxFooterSearchBlocks <= 0 {
			return dre.ErrRange
		}
		hasWindow := used["max-stream-blocks"] || used["max-footer-search-blocks"]
		if hasWindow || used["max-file-blocks"] || many || used["scan-block"] || used["min-size"] || used["max-size"] || used["min-grade"] || used["min-conf"] {
			if supplied {
				if *blockSize <= 0 || !(many || used["scan-block"] || used["max-file-blocks"] || hasWindow) {
					return dre.ErrRange
				}
				carve.BlockSize = *blockSize
			}
			q.CarveFilter = &carve
		}
		if *rawMode {
			q.RawBlockSize = 4096
			if supplied {
				q.RawBlockSize = *blockSize
			}
			if q.RawBlockSize <= 0 {
				return dre.ErrRange
			}
		} else if supplied && q.CarveFilter == nil {
			return errors.New("--blocksize requires a block selection, validation window, output ceiling or raw fragments")
		}
		if *prior != "" {
			spec, e := readSpec[dre.PriorFile](*prior)
			if e != nil {
				return e
			}
			q.PriorFile = &spec
		}
		if *storage != "" {
			if q.Source != "" {
				return dre.ErrGrant
			}
			spec, e := readSpec[dre.Storage](*storage)
			if e != nil {
				return e
			}
			q.Storage = &spec
		}
		if q.ExpectedFile != nil && (q.Selecting() || len(q.MatchSHA256) > 0) {
			return errors.New("use one expected file without additional object or SHA256 filters")
		}
		p, err := dre.Plan(q)
		if err != nil {
			return err
		}
		if (used["no-dedup"] || used["dedup"]) && !slices.Contains(p.Request.Methods, "ext4.aggressive") {
			return dre.ErrGrant
		}
		return enc.Encode(p)
	case "diagnose":
		work := fs.String("work", "", "approved job root")
		id := fs.String("job", "", "job ID")
		snapshot := fs.String("snapshot", "", "optional checkpoint version from query --stats")
		if e := parse(); e != nil {
			return e
		}
		if *work == "" || *id == "" {
			return dre.ErrGrant
		}
		report, e := dre.Diagnose(ctx, *work, *id, *snapshot)
		if e != nil {
			return e
		}
		enc.SetIndent("", "")
		return enc.Encode(report)
	case "ext4-record":
		return ext4Record(ctx, fs, parse, enc, os.Stdin)
	case "workbook-batch":
		return findWorkbooks(ctx, fs, parse, enc, os.Stdin)
	case "workbook-find":
		return findWorkbook(ctx, fs, parse, enc, os.Stdin)
	case "zip-content":
		return zipContent(ctx, fs, parse, enc)
	case "verify":
		return verifyOutput(ctx, fs, parse, enc)
	case "preview":
		plan := fs.String("plan", "", "original report-only plan with explicit preview allowance")
		approval := fs.String("approve", "", "original reviewed plan ID")
		snapshot := fs.String("snapshot", "", "current snapshot from query --stats")
		var ranges []dre.SampleRange
		fs.Func("take", "CANDIDATE@START:LENGTH in logical bytes, repeatable", func(s string) error {
			id, w, ok := strings.Cut(s, "@")
			if !ok || id == "" || len(ranges) >= dre.MaxSampleRanges {
				return dre.ErrRange
			}
			span, e := parseSpan(w)
			if e != nil {
				return e
			}
			ranges = append(ranges, dre.SampleRange{CandidateID: id, Logical: span})
			return nil
		})
		if err := parse(); err != nil {
			return err
		}
		if *approval == "" || *plan == "" || *snapshot == "" || len(ranges) == 0 {
			return dre.ErrGrant
		}
		p, err := readSpec[dre.PlanSpec](*plan)
		if err != nil {
			return err
		}
		result, err := dre.ReadSamples(ctx, p, dre.Grant{PlanID: *approval}, *snapshot, ranges)
		if err != nil {
			return err
		}
		return enc.Encode(result)
	case "compose":
		var plan, vg, lv string
		var choices dre.ChoiceQuery
		var list bool
		fs.BoolFunc("list", "list compact storage choices without generating a manifest", func(s string) error {
			if list || s != "true" {
				return dre.ErrRange
			}
			list = true
			return nil
		})
		integer := func(dst *int, lo, hi int) func(string) error {
			set := false
			return func(s string) error {
				n, e := strconv.Atoi(s)
				if set || e != nil || n < lo || n > hi {
					return dre.ErrRange
				}
				set = true
				*dst = n
				return nil
			}
		}
		fs.Func("offset", "first saved choice to return", integer(&choices.Offset, 0, 1<<21))
		fs.Func("limit", "maximum rows, default 16, maximum 128", integer(&choices.Limit, 1, 128))
		once := func(dst *string) func(string) error {
			return func(s string) error {
				if *dst != "" || s == "" {
					return dre.ErrGrant
				}
				*dst = s
				return nil
			}
		}
		fs.Func("plan", "completed storage inspection plan", once(&plan))
		fs.Func("snapshot", "observation digest required for later pages", once(&choices.Snapshot))
		fs.Func("vg-digest", "committed LVM volume group text digest", once(&vg))
		fs.Func("lv", "logical volume name", once(&lv))
		var arrays []string
		var missing []int
		fs.Func("missing-slot", "confirm each absent zero-based slot of one MD array (repeatable)", func(s string) error {
			n, e := strconv.Atoi(s)
			if e != nil || n < 0 || n >= 256 || len(missing) >= 255 || s != strconv.Itoa(n) {
				return dre.ErrRange
			}
			missing = append(missing, n)
			return nil
		})
		fs.Func("array", "selected lowercase MD UUID (repeatable)", func(s string) error {
			if len(arrays) >= 256 || s == "" {
				return dre.ErrRange
			}
			arrays = append(arrays, s)
			return nil
		})
		if err := parse(); err != nil {
			return err
		}
		var paging bool
		fs.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "offset", "limit", "snapshot":
				paging = true
			}
		})
		hasLV := vg != "" || lv != ""
		if plan == "" || len(missing) > 0 && (list || hasLV || len(arrays) != 1) || !list && paging || hasLV && (vg == "" || lv == "") {
			return dre.ErrGrant
		}
		if list {
			if hasLV || len(arrays) != 0 {
				return dre.ErrGrant
			}
		} else if hasLV == (len(arrays) > 0) {
			return dre.ErrGrant
		}
		p, err := readSpec[dre.PlanSpec](plan)
		if err != nil {
			return err
		}
		if list {
			rows, e := dre.ListStorageChoices(ctx, p, choices)
			if e != nil {
				return e
			}
			return json.NewEncoder(out).Encode(rows)
		}
		var g dre.Storage
		if lv != "" {
			g, err = dre.ComposeLVM(ctx, p, vg, lv)
		} else if len(missing) > 0 {
			g, err = dre.ComposeMDMissing(ctx, p, arrays[0], missing...)
		} else {
			g, err = dre.ComposeMD(ctx, p, arrays...)
		}
		if err != nil {
			return err
		}
		return enc.Encode(g)
	case "run", "resume":
		plan := fs.String("plan", "", "JSON plan file")
		approval := fs.String("approve", "", "original reviewed plan ID")
		if err := parse(); err != nil {
			return err
		}
		if *approval == "" {
			return dre.ErrGrant
		}
		p, err := readSpec[dre.PlanSpec](*plan)
		if err != nil {
			return err
		}
		run := dre.Run
		if command == "resume" {
			run = dre.Resume
		}
		r, err := run(ctx, p, dre.Grant{PlanID: *approval})
		if r.Summary.JobID != "" {
			if e := enc.Encode(r.Summary); e != nil {
				return errors.Join(err, e)
			}
		}
		if err == nil && len(p.Request.ProbeBlockSizes) > 0 {
			return probeStatus(r.Summary)
		}
		return err
	case "query", "explain":
		work := fs.String("work", "", "job root from plan")
		id := fs.String("job", "", "job ID from run")
		if command == "query" {
			summary := fs.Bool("summary", false, "only return counters")
			stats := fs.Bool("stats", false, "compact checkpoint statistics by driver, grade and disposition")
			allocationBrief := fs.Bool("allocation-brief", false, "saved current allocation totals only, optionally --limit 1..16 bins by free bytes")
			jsonl := fs.Bool("jsonl", false, "one summary, a page of compact candidates, then an end record")
			grade := fs.String("grade", "", "filter --jsonl by exact evidence grade")
			selected := fs.Bool("selected-only", false, "show only explicitly selected candidates in a finished --jsonl query, including withheld items")
			var receipt string
			fs.Func("receipt-sha256", "look up ordinary delivery receipts by exact SHA-256 without rereading the source or outputs", func(v string) error {
				if v == "" || receipt != "" {
					return dre.ErrRange
				}
				receipt = v
				return nil
			})
			seal := new(string)
			fs.Func("snapshot", "pin a JSONL, receipt or directory page or an allocation brief to a saved checkpoint checksum", func(s string) error {
				if s == "" || *seal != "" {
					return dre.ErrRange
				}
				*seal = s
				return nil
			})
			prior := fs.String("compare", "", "compare committed deliveries against an earlier job")
			var batchRefs []int
			fs.Func("directory-entries", "one to 64 distinct directory references separated by commas", func(s string) error {
				if batchRefs != nil || len(s) > dre.MaxDirectoryEntries*6-1 {
					return dre.ErrRange
				}
				for piece := range strings.SplitSeq(s, ",") {
					n, err := strconv.ParseUint(piece, 10, 15)
					if err != nil || len(batchRefs) >= dre.MaxDirectoryEntries || strconv.FormatUint(n, 10) != piece {
						return dre.ErrRange
					}
					batchRefs = append(batchRefs, int(n))
				}
				return nil
			})
			entryRef := -1
			fs.Func("directory-entry", "explain a zero-based directory entry reference from the pinned tree", func(s string) error {
				n, err := strconv.ParseUint(s, 10, 15)
				if err != nil || entryRef != -1 || strconv.FormatUint(n, 10) != s {
					return dre.ErrRange
				}
				entryRef = int(n)
				return nil
			})
			coverage := fs.Bool("directory-coverage", false, "count observed names by target and path completeness, with up to 32 gap groups")
			withSnapshot := fs.Bool("with-snapshot", false, "check and return the current directory inspection snapshot")
			hints := directoryHints(fs)
			directoryTree := fs.Bool("directory-tree", false, "show directory inspection hints only, never confirmed export paths")
			tree := fs.Bool("tree", false, "browse a page of confirmed paths in the saved report")
			var q dre.TreeQuery
			fs.StringVar(&q.Directory, "directory", "", "exact directory for --tree (default root)")
			fs.BoolVar(&q.Unplaced, "unplaced", false, "show hints, unnamed candidates and carving with --tree")
			fs.StringVar(&q.Driver, "driver", "", "filter --tree or --jsonl by driver")
			fs.StringVar(&q.Object, "object", "", "filter --tree by exact filesystem object ID")
			fs.IntVar(&q.Offset, "offset", 0, "first row for a paginated query")
			fs.IntVar(&q.Limit, "limit", 0, "query page size (default 64, maximum 256)")
			if err := parse(); err != nil {
				return err
			}
			used := map[string]bool{}
			fs.Visit(func(f *flag.Flag) { used[f.Name] = true })
			if *hints == (dre.DirectoryHintFilter{}) {
				hints = nil
			} else if !*directoryTree && !*coverage {
				return errors.New("directory hints require --directory-tree or --directory-coverage")
			}
			if used["directory-coverage"] {
				if !*coverage || used["limit"] && q.Limit <= 0 || used["offset"] && (!used["limit"] || *seal == "") {
					return dre.ErrRange
				}
				for k := range used {
					switch k {
					case "work", "job", "directory-coverage", "snapshot", "limit", "offset":
					default:
						if !strings.HasPrefix(k, "hint-") {
							return errors.New("directory coverage accepts only a snapshot, gap pagination and diagnostic filters")
						}
					}
				}
				report, e := dre.QueryDirectoryCoverage(ctx, *work, *id, *seal, dre.DirectoryCoverageQuery{Filter: hints, Limit: q.Limit, Offset: q.Offset})
				if e != nil {
					return e
				}
				return json.NewEncoder(out).Encode(report)
			}
			if used["directory-entry"] || used["directory-entries"] {
				if used["directory-entry"] && used["directory-entries"] {
					return dre.ErrRange
				}
				for name := range used {
					switch name {
					case "work", "job", "directory-entry", "directory-entries", "snapshot":
					default:
						return errors.New("directory entry accepts only a job and its directory snapshot")
					}
				}
				if *seal == "" {
					return errors.New("directory entry requires --snapshot from --directory-tree --with-snapshot")
				}
				if used["directory-entries"] {
					group, err := dre.QueryDirectoryEntries(ctx, *work, *id, *seal, batchRefs)
					if err != nil {
						return err
					}
					return json.NewEncoder(out).Encode(group)
				}
				item, err := dre.QueryDirectoryEntry(ctx, *work, *id, *seal, entryRef)
				if err != nil {
					return err
				}
				return json.NewEncoder(out).Encode(item)
			}
			if used["with-snapshot"] || used["directory-tree"] && used["snapshot"] {
				if !*directoryTree || used["with-snapshot"] && (!*withSnapshot || used["snapshot"]) || used["snapshot"] && *seal == "" || *summary && (used["offset"] || used["limit"]) || used["limit"] && q.Limit <= 0 {
					return dre.ErrRange
				}
				for name := range used {
					switch name {
					case "work", "job", "directory-tree", "summary", "offset", "limit", "snapshot", "with-snapshot":
					default:
						if !strings.HasPrefix(name, "hint-") {
							return errors.New("directory snapshots accept only diagnostic filters and pagination")
						}
					}
				}
				page, e := dre.QueryDirectorySnapshot(ctx, *work, *id, *seal, dre.DirectoryTreeQuery{Filter: hints, Offset: q.Offset, Limit: q.Limit, Summary: *summary})
				if e != nil {
					return e
				}
				return json.NewEncoder(out).Encode(page)
			}
			if used["allocation-brief"] {
				for name := range used {
					switch name {
					case "work", "job", "allocation-brief", "limit", "snapshot":
					default:
						return errors.New("allocation brief accepts only a snapshot and a bin limit")
					}
				}
				if !*allocationBrief || used["limit"] && q.Limit <= 0 || used["snapshot"] && *seal == "" {
					return dre.ErrRange
				}
				brief, e := dre.QueryAllocationBrief(ctx, *work, *id, dre.AllocationBriefQuery{Snapshot: *seal, Limit: q.Limit})
				if e != nil {
					return e
				}
				return json.NewEncoder(out).Encode(brief)
			}
			if used["receipt-sha256"] {
				for name := range used {
					switch name {
					case "work", "job", "receipt-sha256", "limit", "offset", "snapshot":
					default:
						return errors.New("receipt lookup accepts only a digest and pagination options")
					}
				}
				if used["limit"] && q.Limit <= 0 || used["snapshot"] && *seal == "" {
					return dre.ErrRange
				}
				page, e := dre.QueryReceipts(ctx, *work, *id, dre.ReceiptQuery{SHA256: receipt, Snapshot: *seal, Offset: q.Offset, Limit: q.Limit})
				if e != nil {
					return e
				}
				return json.NewEncoder(out).Encode(page)
			}
			comparing := used["compare"]
			if *stats || *jsonl {
				for name := range used {
					switch name {
					case "work", "job":
						continue
					case "stats":
						if *stats {
							continue
						}
					case "jsonl", "selected-only", "driver", "grade", "offset", "limit", "snapshot":
						if *jsonl && !*stats {
							continue
						}
					}
					return errors.New("compact queries cannot combine these options")
				}
				if *stats {
					s, e := dre.QueryStats(ctx, *work, *id)
					if e != nil {
						return e
					}
					return json.NewEncoder(out).Encode(s)
				}
				if used["grade"] && *grade == "" || used["driver"] && q.Driver == "" || used["snapshot"] && *seal == "" {
					return errors.New("empty query filter")
				}
				return dre.QueryJSONL(ctx, out, *work, *id, dre.JSONLQuery{SelectedOnly: *selected, Driver: q.Driver, Grade: *grade, Offset: q.Offset, Limit: q.Limit, Snapshot: *seal})
			}
			if used["selected-only"] || used["grade"] || used["snapshot"] {
				return errors.New("selected-only, grade and snapshot require --jsonl")
			}
			if *directoryTree {
				if comparing || *tree || q.Unplaced || q.Directory != "" || q.Driver != "" || q.Object != "" {
					return errors.New("directory evidence cannot use recovery filters")
				}
				page, e := dre.QueryDirectoryTree(ctx, *work, *id, dre.DirectoryTreeQuery{Filter: hints, Offset: q.Offset, Limit: q.Limit, Summary: *summary})
				if e != nil {
					return e
				}
				return enc.Encode(page)
			}
			if comparing {
				if *prior == "" || *tree || q.Unplaced || q.Directory != "" || q.Driver != "" || q.Object != "" {
					return errors.New("--compare requires a prior job ID and cannot use directory filters")
				}
				page, e := dre.QueryComparison(ctx, *work, *prior, *id, dre.CompareQuery{Offset: q.Offset, Limit: q.Limit, Summary: *summary})
				if e != nil {
					return e
				}
				return enc.Encode(page)
			}
			if *tree {
				if *summary {
					return errors.New("--summary and --tree cannot be combined")
				}
				page, e := dre.QueryTree(ctx, *work, *id, q)
				if e != nil {
					return e
				}
				return enc.Encode(page)
			}
			if q != (dre.TreeQuery{}) {
				return errors.New("directory browsing filters require --tree")
			}
			r, e := dre.Query(*work, *id)
			if e != nil {
				return e
			}
			if *summary {
				return enc.Encode(r.Summary)
			}
			return enc.Encode(r)
		}
		name := fs.String("candidate", "", "candidate ID from query")
		if err := parse(); err != nil {
			return err
		}
		x, e := dre.Explain(*work, *id, *name)
		if e != nil {
			return e
		}
		return enc.Encode(x)
	default:
		return fmt.Errorf("unknown command %q", command)
	}
}
