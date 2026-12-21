package lucene

import (
	"encoding/hex"
	"strings"
	"testing"
)

func TestClassificationScope(t *testing.T) {
	kinds := map[string]bool{}
	for name, ext := range extensions {
		kinds[ext] = true
		h := describe(name, -7)
		if h.NameHex != hex.EncodeToString([]byte(name)) || h.Version != -7 || h.Classification != "exact" || h.ExtensionHint != ext {
			t.Fatal(name, h)
		}
		for _, bad := range []string{" " + name, name + " ", name + "\x00", name + "/t", strings.ToUpper(name)} {
			if v := describe(bad, 7); v.Classification != "unknown" || v.ExtensionHint != "lucene" {
				t.Fatal(bad, v)
			}
		}
	}
	if len(extensions) != 123 || len(kinds) != 35 {
		t.Fatal(len(extensions), len(kinds))
	}
	for in, want := range map[string]string{
		"Lucene87StoredFieldsZstandard": "fdt", "Lucene50StoredFieldsZstandardData": "fdt",
		"Lucene90FieldsIndexIdx": "fdx", "Lucene94FieldInfos": "fnm",
		"BlockTreeTermsDict": "tim", "BlockTreeTermsIndex": "tip", "BlockTreeTermsMeta": "tmd",
		"Lucene90CompoundData": "cfs", "Lucene90CompoundEntries": "cfe",
		"Lucene90SegmentInfo": "si", "Lucene90DocValuesData": "dvd", "Lucene90DocValuesMetadata": "dvm",
		"Lucene90PointsFormatData": "kdd", "Lucene912PostingsWriterPay": "pay", "Lucene99HnswVectorsFormatIndex": "vex",
		"lucene94HnswVectorsFormatData": "vec", "lucene92HnswVectorsFormatMeta": "vem",
		"Lucene102BinaryQuantizedVectorsFormatMeta": "vemb", "Lucene104PostingsWriterMeta": "psm",
		"segments": "lucene", "segments_4": "lucene", "Lucene999FieldInfos": "lucene",
	} {
		if got := describe(in, 0); got.ExtensionHint != want {
			t.Fatal(in, got, want)
		}
	}
}
