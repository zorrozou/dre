package lucene

import (
	"encoding/hex"
	"strings"

	c "github.com/zorrozou/dre/internal/contracts"
)

// Exact identifiers, not substring searches. Versions within a codec family
// are intentionally explicit. Header names never become host path components.
// A match predicts a conventional suffix, not the identity of a segment.
var extensions = func() map[string]string {
	out := map[string]string{}
	family := func(generations string, types ...string) {
		for _, g := range strings.Fields(generations) {
			prefix := "Lucene" + g
			if g == "-" {
				prefix = ""
			} else if strings.HasPrefix(g, "v") {
				prefix = "lucene" + g[1:]
			}
			for _, pair := range types {
				role, ext, _ := strings.Cut(pair, "=")
				name := prefix + role
				if out[name] != "" || ext == "" {
					panic("invalid Lucene identifier declaration")
				}
				out[name] = ext
			}
		}
	}
	family("-", "BlockTreeTermsDict=tim", "BlockTreeTermsIndex=tip", "BlockTreeTermsMeta=tmd")
	family("50 90", "CompoundData=cfs", "CompoundEntries=cfe", "LiveDocs=liv", "TermVectorsData=tvd")
	family("50 60 90 94", "FieldInfos=fnm")
	family("50 62 70 86 90", "SegmentInfo=si")
	family("50 87 90", "StoredFieldsFastData=fdt", "StoredFieldsHighData=fdt")
	family("50", "StoredFieldsZstandardData=fdt", "StoredFieldsFastIndex=fdx", "StoredFieldsHighIndex=fdx", "StoredFieldsZstandardIndex=fdx", "TermVectorsIndex=tvx")
	family("87", "StoredFieldsZstandard=fdt")
	family("85 90", "FieldsIndexMeta=fdm", "FieldsIndexIdx=fdx", "TermVectorsIndexMeta=tvm", "TermVectorsIndexIdx=tvx")
	family("53 70 80 90", "NormsData=nvd", "NormsMetadata=nvm")
	family("54 70 80 90", "DocValuesData=dvd", "DocValuesMetadata=dvm")
	family("60", "PointsFormatData=dim", "PointsFormatMeta=dii")
	family("86 90", "PointsFormatData=kdd", "PointsFormatIndex=kdi", "PointsFormatMeta=kdm")
	family("50 84 90 99 912 101 103 104", "PostingsWriterDoc=doc", "PostingsWriterPos=pos", "PostingsWriterPay=pay")
	family("912 101 103 104", "PostingsWriterMeta=psm")
	family("90 91 92 94 95 v92 v94", "HnswVectorsFormatData=vec")
	family("90 91 92 94 95 99 v92 v94", "HnswVectorsFormatIndex=vex", "HnswVectorsFormatMeta=vem")
	family("99", "FlatVectorsFormatData=vec", "FlatVectorsFormatMeta=vemf")
	family("99 104", "ScalarQuantizedVectorsFormatData=veq", "ScalarQuantizedVectorsFormatMeta=vemq")
	family("102", "BinaryQuantizedVectorsFormatData=veb", "BinaryQuantizedVectorsFormatMeta=vemb")
	return out
}()

func describe(name string, version int32) c.FormatHeader {
	h := c.FormatHeader{NameHex: hex.EncodeToString([]byte(name)), Version: version, Classification: "unknown", ExtensionHint: "lucene"}
	if suffix, ok := extensions[name]; ok {
		h.Classification, h.ExtensionHint = "exact", suffix
	} else if name == "segments" {
		// A commit point has a generation in its original name, not a file
		// extension. No generation may be derived from the codec name.
		h.Classification = "commit-point"
	}
	return h
}
