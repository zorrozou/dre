package catalog

import (
	"bytes"

	c "github.com/zorrozou/dre/internal/contracts"
)

// Each entry records a score observed on a named synthetic fixture. This
// assigns a reference class, never a probability or a content verdict.
// Rule order matters when a specific prefix precedes a generic family.
type profile struct {
	rule, driver  string
	points        int
	prefix, codec string
}

var profiles = []profile{
	{"F001", "jpeg", 95, "\xff\xd8\xff\xe0", ""},
	{"F002", "jpeg", 95, "\xff\xd8\xff\xe1", ""},
	{"F003", "jpeg", 90, "\xff\xd8\xff", ""},
	{"F004", "png", 98, "", ""},
	{"F005", "gif", 97, "GIF89a", ""},
	{"F006", "gif", 97, "GIF87a", ""},
	{"F007", "bmp", 90, "", ""},
	{"F008", "webp", 92, "", ""},
	{"F009", "tiff", 85, "II*\x00", ""},
	{"F010", "tiff", 85, "MM\x00*", ""},
	{"F011", "pdf", 96, "", ""},
	{"F012", "zip", 95, "", ""},
	{"F013", "elf", 88, "", ""},
	{"F014", "pe", 85, "", ""},
	{"F015", "class", 90, "", ""},
	{"F016", "macho", 42, "\xcf\xfa\xed\xfe", ""},
	{"F017", "macho", 42, "\xfe\xed\xfa\xcf", ""},
	{"F018", "macho", 85, "\xca\xfe\xba\xbe", ""},
	{"F019", "sqlite", 93, "", ""},
	{"F020", "wav", 92, "", ""},
	{"F021", "mp3", 82, "\xff\xfb", ""},
	{"F022", "mp3", 82, "\xff\xfa", ""},
	{"F023", "mp3", 80, "ID3", ""},
	{"F025", "ogg", 85, "", ""},
	{"F027", "mp4", 85, "", ""},
	{"F028", "gzip", 97, "\x1f\x8b\x08", ""},
	{"F030", "bzip2", 97, "BZh1", ""},
	{"F031", "bzip2", 90, "BZh", ""},
	{"F032", "xz", 97, "", ""},
	{"F033", "lz4", 95, "", ""},
	{"F034", "zstd", 97, "", ""},
	{"F035", "lzma", 85, "\x5d\x00\x00\x80\x00", ""},
	{"F036", "lzma", 82, "\x5d\x00\x00\x00\x01", ""},
	{"F037", "zlib", 80, "\x78\x01", ""},
	{"F038", "zlib", 80, "\x78\x5e", ""},
	{"F039", "zlib", 82, "\x78\x9c", ""},
	{"F040", "zlib", 80, "\x78\xda", ""},
	{"F041", "lzop", 88, "", ""},
	{"F042", "tar", 93, "", ""},
	{"F044", "rar", 93, "Rar!\x1a\x07\x01\x00", ""},
	{"F045", "rar", 93, "Rar!\x1a\x07\x00", ""},
	{"F046", "cpio", 78, "\xc7\x71", ""},
	{"F047", "cpio", 85, "070701", ""},
	{"F048", "iso", 85, "", ""},
	{"F049", "ar", 95, "", ""},
	{"F050", "lucene", 93, "", "Lucene87StoredFieldsFastData"},
	{"F051", "lucene", 93, "", "Lucene87StoredFieldsHighData"},
	{"F052", "lucene", 93, "", "Lucene87StoredFieldsZstandard"},
	{"F054", "lucene", 90, "", "Lucene60FieldInfos"},
	{"F055", "lucene", 90, "", "Lucene86SegmentInfo"},
	{"F056", "lucene", 93, "", "Lucene50CompoundData"},
	{"F057", "lucene", 90, "", "Lucene50CompoundEntries"},
	{"F061", "lucene", 88, "", "Lucene90DocValuesData"},
	{"F063", "translog-hint", 80, "", ""},
	{"F064", "binlog", 85, "", ""},
	{"F065", "lucene", 85, "", ""},
}

// Bound the temporary prefix to eight bytes already observed by Build.
// A gap interrupts it. Never persist the prefix or request another read.
type firstBytes struct {
	data [8]byte
	n    int
}

func (b *firstBytes) add(at int64, body []byte) {
	if at == int64(b.n) && b.n < len(b.data) {
		b.n += copy(b.data[b.n:], body)
	}
}
func (b *firstBytes) reference(x *c.Candidate) *c.ReferenceScore {
	for _, p := range profiles {
		if p.driver == x.Driver && (p.codec == "" || p.codec == x.Codec) && bytes.HasPrefix(b.data[:b.n], []byte(p.prefix)) {
			return &c.ReferenceScore{Rule: p.rule, Points: p.points}
		}
	}
	return nil
}

// Eligible rechecks stored class and threshold before delivering a candidate.
// It is a record consistency check; the source fingerprint is independent.
func Eligible(f *c.CarveFilter, x *c.Candidate) bool {
	if f == nil {
		return x.ReferenceScore == nil
	}
	if !f.GradeAllowed(x.Grade) {
		return false
	}
	s := x.ReferenceScore
	if f.MinConfidence == nil {
		return s == nil
	}
	if s == nil {
		return *f.MinConfidence == 0
	}
	if s.Points < *f.MinConfidence {
		return false
	}
	for _, p := range profiles {
		if p.driver != x.Driver || p.codec != "" && p.codec != x.Codec {
			continue
		}
		if p.rule == s.Rule {
			return p.points == s.Points
		}
		if p.codec != "" || p.prefix == "" {
			return false
		}
	}
	return false
}
