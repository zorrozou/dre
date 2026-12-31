// Package driver provides a closed registry. Only drivers explicitly named by
// a canonical plan can inspect their signatures or evaluate a candidate.
package driver

import (
	"context"
	"fmt"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/media/iso9660"
	"github.com/zorrozou/dre/internal/validate"
	bin "github.com/zorrozou/dre/internal/validate/binary"
	"github.com/zorrozou/dre/internal/validate/cfb"
	"github.com/zorrozou/dre/internal/validate/gzip"
	"github.com/zorrozou/dre/internal/validate/lucene"
	"github.com/zorrozou/dre/internal/validate/pdf"
	"github.com/zorrozou/dre/internal/validate/plain"
	"slices"
)

type Checker func(context.Context, content.View, int64, []int64, c.Request) ([]validate.Match, error)
type Driver struct {
	Name string
	// An empty revision inherits the engine algorithm. Upgraded defaults
	// and opt-in rules bind their own versions to the approved plan.
	Revision string
	// Blocks opts into aligned block discovery instead of literal signatures.
	Blocks func(c.Request) (validate.Grid, error)
	Header string
	// Alternatives use distinct literals of the same width and share
	// offset, prefilter, validation and the driver's marker allowance.
	Alternatives []string
	Offset       int64 // file-relative location of Header
	// ProbeMin permits a shorter prefix only at the authorized end or a
	// missing region. Accept must be conservative on incomplete input.
	ProbeMin  int
	ProbeSize int               // includes the literal bytes
	Accept    func([]byte) bool // optional, pure prefilter before charging a marker
	Footer    string
	Check     Checker
	// UntilNext clips a heuristic candidate to the nearest later
	// selected marker. A checksum or explicit length takes precedence
	// in other drivers and is never clipped by unrelated content.
	UntilNext bool
	// PreviousHeaders is needed if a record may be part of an archive that
	// started before a validation checkpoint.
	PreviousHeaders bool
	Prepare         func(context.Context, content.View, []int64, []int64, c.Request) (validate.Prepared, error)
}

// SupportsFreeScan excludes block grids, displaced and variable probes
// and drivers whose interpretation depends on omitted neighbouring hits.
func (d Driver) SupportsFreeScan() bool {
	return d.Blocks == nil && d.Header != "" && d.Offset == 0 && d.ProbeMin == 0 && !d.UntilNext && !d.PreviousHeaders
}

var all = []Driver{
	{Name: "lucene", Revision: "lucene/3", Prepare: lucene.Prepare, Header: "\x3f\xd7\x6c\x17", Footer: "\xc0\x28\x93\xe8", Check: func(ctx context.Context, v content.View, off int64, feet []int64, q c.Request) ([]validate.Match, error) {
		return lucene.Check(ctx, v, off, feet, q.MaxRecord)
	}},
	{Name: "gzip", Header: "\x1f\x8b\x08", Check: func(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
		return gzip.Check(ctx, v, off, q.MaxRecord, q.MaxExpanded)
	}},
	{Name: "zlib", Revision: "zlib/1", Header: "\x78\x01", Alternatives: []string{"\x78\x5e", "\x78\x9c", "\x78\xda"}, ProbeMin: 7, ProbeSize: 25, Accept: bin.ZlibHeader, Check: bin.Zlib},
	{Name: "bzip2", Revision: "bzip2/1", Header: "BZh", ProbeSize: 10, Accept: bin.BzipHeader, Check: bin.Bzip},
	{Name: "xz", Revision: "xz/1", Header: bin.XZMagic, Check: bin.XZ},
	{Name: "lzma", Revision: "lzma/1", Header: bin.LZMA8, Alternatives: []string{bin.LZMA16}, ProbeMin: 14, ProbeSize: 64, Accept: bin.LZMAHeader, Check: bin.LZMA},
	{Name: "zstd", Revision: "zstd/1", Header: bin.ZstdMagic, Check: bin.Zstd},
	{Name: "lzop", Revision: "lzop/1", Header: bin.LzopMagic, Check: bin.Lzop},
	{Name: "lz4", Revision: "lz4/1", Header: bin.LZ4Magic, Check: bin.LZ4},
	{Name: "cpio", Revision: "cpio/1", Header: "07", Alternatives: []string{"\xc7\x71", "\x71\xc7"}, ProbeSize: 256, ProbeMin: 28, Accept: bin.CPIOHeader, PreviousHeaders: true, Prepare: bin.PrepareCPIO, Check: bin.CPIO},
	{Name: "7z", Revision: "7z/1", Header: bin.SevenMagic, Check: bin.SevenZip},
	{Name: "rar", Revision: "rar/1", Header: bin.RAR4Magic, Alternatives: []string{bin.RAR5Marker}, Check: bin.RAR},
	{Name: "ar", Revision: "ar/1", Header: bin.ArMagic, PreviousHeaders: true, Prepare: bin.PrepareAr, Check: bin.Ar},
	{Name: "tar", Revision: "tar/1", Header: "ustar", Offset: 257, PreviousHeaders: true, Prepare: bin.PrepareTar, Check: bin.Tar},
	{Name: "tiff", Revision: "tiff/1", Header: "II*\x00", Alternatives: []string{"MM\x00*", "II+\x00", "MM\x00+"}, ProbeSize: 8, Accept: bin.TIFFHeader, Check: bin.TIFF},
	{Name: "bmp", Revision: "bmp/1", Header: "BM", ProbeSize: 18, Accept: bin.BMPHeader, Check: bin.BMP},
	{Name: "webp", Revision: "webp/1", Header: "RIFF", ProbeSize: 12, Accept: bin.WebPHeader, Check: bin.WebP},
	{Name: "mkv", Revision: "mkv/1", Header: bin.MatroskaMagic, Check: bin.Matroska},
	{Name: "mp4", Revision: "mp4/1", Header: "ftyp", Offset: 4, PreviousHeaders: true, Prepare: bin.PrepareMP4, Check: bin.MP4},
	{Name: "rpm", Revision: "rpm/1", Header: bin.RPMMagic, ProbeSize: 6, Accept: bin.RPMHeader, Check: bin.RPM},
	{Name: "pgheap", Revision: "pgheap/1", Header: bin.PGHeapMagic, Offset: 16, Check: bin.PGHeap},
	{Name: "pgwal", Revision: "pgwal/1", Header: "\x18\xd1", Alternatives: []string{"\x01\xd1", "\x06\xd1", "\x0d\xd1", "\x10\xd1", "\x13\xd1", "\x16\xd1"}, ProbeSize: 40, Accept: bin.PGWALHeader, Check: bin.PGWAL},
	{Name: "innodb", Revision: "innodb/1", Header: bin.InnoMagic, Offset: 24, ProbeSize: 34, Accept: bin.InnoHeader, Check: bin.InnoDB},
	{Name: "translog", Revision: "translog/1", Header: bin.TranslogMagic, Check: bin.Translog},
	{Name: "translog-hint", Revision: "translog-hint/1", Header: bin.TranslogHintMagic, UntilNext: true, Check: bin.TranslogHint},
	{Name: "binlog", Revision: "binlog/1", Header: bin.BinlogMagic, ProbeSize: 9, Accept: bin.BinlogHeader, Check: bin.Binlog},
	{Name: "mp3", Revision: "mp3/1", Header: "\xff\xfb", Alternatives: []string{"\xff\xfa", "\xff\xf3", "\xff\xf2", "\xff\xe3", "\xff\xe2", "ID"}, ProbeSize: 8, ProbeMin: 4, Accept: bin.MP3Header, PreviousHeaders: true, Prepare: bin.PrepareMP3, Check: bin.MP3},
	{Name: "flv", Revision: "flv/1", Header: "FLV\x01", ProbeSize: 9, Accept: bin.FLVHeader, Check: bin.FLV},
	{Name: "ogg", Revision: "ogg/1", Header: "OggS", ProbeSize: 27, Accept: bin.OggHeader, PreviousHeaders: true, Prepare: bin.PrepareOgg, Check: bin.Ogg},
	{Name: "wav", Revision: "wav/1", Header: "RIFF", ProbeSize: 12, Accept: bin.WaveHeader, Check: bin.Wave},
	{Name: "sqlite", Revision: "sqlite/1", Header: "SQLite format 3\x00", Check: bin.SQLite},
	{Name: "iso", Revision: "iso/1", Header: iso9660.Signature, Offset: iso9660.Primary, Check: bin.ISO},
	{Name: "jpeg", Revision: "jpeg/2", Header: "\xff\xd8\xff", ProbeSize: 4, Accept: bin.JPEGHeader, Check: bin.JPEG},
	{Name: "png", Revision: "png/1", Header: bin.PNGMagic, Check: bin.PNG},
	{Name: "gif", Revision: "gif/1", Header: "GIF8", ProbeSize: 6, Accept: bin.GIFHeader, Check: bin.GIF},
	{Name: "zip", Revision: "zip/2", Header: bin.ZIPEnd, ProbeSize: 22, Accept: bin.ZIPEndHeader, Check: bin.ZIP},
	{Name: "cfb", Revision: "cfb/2", Header: cfb.Magic, ProbeSize: 76, Accept: cfb.Header, Check: cfb.Check},
	{Name: "emf", Revision: "emf/1", Header: bin.EMFMagic, Offset: 40, ProbeSize: 48, Accept: bin.EMFHeader, Check: bin.EMF},
	{Name: "pdf", Revision: "pdf/1", Header: "%PDF-", ProbeSize: 9, Accept: pdf.Header, Footer: "%%EOF", Check: pdf.Check},
	{Name: "elf", Revision: "elf/1", Header: "\x7fELF", ProbeSize: 16, Accept: bin.ELFHeader, Check: bin.ELF},
	{Name: "pe", Revision: "pe/1", Header: "MZ", ProbeSize: 64, Accept: bin.PEHeader, Check: bin.PE},
	{Name: "class", Revision: "class/1", Header: bin.ClassMagic, ProbeSize: 10, Accept: bin.ClassHeader, Check: bin.JavaClass},
	{Name: "macho", Revision: "macho/1", Header: "\xcf\xfa\xed\xfe", Alternatives: []string{"\xfe\xed\xfa\xcf", "\xce\xfa\xed\xfe", "\xfe\xed\xfa\xce", "\xca\xfe\xba\xbe", "\xca\xfe\xba\xbf"}, ProbeSize: 8, Accept: bin.MachHeader, Check: bin.Mach},
	{Name: "text", Revision: "text/1", Blocks: plain.Blocks},
	{Name: "zip-entry", Revision: "zip-entry/2", Header: bin.ZIPLocal, ProbeSize: 30, Accept: bin.ZIPEntryHeader, Check: bin.ZIPEntry},
}

func defaults() []Driver {
	var out []Driver
	for _, d := range all {
		if d.Name == "lucene" || d.Name == "gzip" {
			out = append(out, d)
		}
	}
	return out
}

func Names() []string {
	var names []string
	for _, d := range all {
		names = append(names, d.Name)
	}
	return names
}
func Select(names []string) ([]Driver, error) {
	if len(names) == 0 {
		return defaults(), nil
	}
	var selected []Driver
	for _, d := range all {
		if slices.Contains(names, d.Name) {
			d.Alternatives = slices.Clone(d.Alternatives)
			selected = append(selected, d)
		}
	}
	if len(selected) != len(names) {
		return nil, fmt.Errorf("%w: unknown or repeated recovery driver", c.ErrGrant)
	}
	return selected, nil
}
