// Test oracle for controlled temporary indexes only. Not part of the DRE binary.
import java.nio.file.*;
import java.util.*;
import org.apache.lucene.analysis.standard.StandardAnalyzer;
import org.apache.lucene.codecs.CodecUtil;
import org.apache.lucene.document.*;
import org.apache.lucene.index.*;
import org.apache.lucene.store.*;

public class LuceneFixtures {
    static void write(Path root, boolean compound) throws Exception {
        Path path = Files.createDirectory(root.resolve(compound ? "compound" : "plain"));
        try (var dir = FSDirectory.open(path); var analyzer = new StandardAnalyzer()) {
            var cfg = new IndexWriterConfig(analyzer);
            cfg.setUseCompoundFile(compound);
            cfg.setMergePolicy(NoMergePolicy.INSTANCE);
            var type = new FieldType(TextField.TYPE_STORED);
            type.setStoreTermVectors(true);
            type.setStoreTermVectorOffsets(true);
            type.setStoreTermVectorPositions(true);
            type.setIndexOptions(IndexOptions.DOCS_AND_FREQS_AND_POSITIONS_AND_OFFSETS);
            type.freeze();
            try (var writer = new IndexWriter(dir, cfg)) {
                for (int i = 0; i < 12; i++) {
                    var d = new Document();
                    d.add(new StringField("key", "item-" + i, Field.Store.YES));
                    d.add(new Field("text", "sealed receipt for test item number " + i, type));
                    d.add(new NumericDocValuesField("amount", 31 + i));
                    d.add(new IntPoint("point", i * i));
                    d.add(new KnnFloatVectorField("near", new float[]{1f, i+2f, 0.5f, i}));
                    writer.addDocument(d);
                    if (i % 4 == 3) writer.commit();
                }
                writer.deleteDocuments(new Term("key", "item-0"));
                writer.commit();
            }
        }
    }

    static void protocol(Path root) throws Exception {
        Path path = Files.createDirectory(root.resolve("protocol"));
        try (var dir = FSDirectory.open(path)) {
            var names = new ArrayList<String>();
            names.add("");
            var all = new StringBuilder();
            for (int b = 0; b < 128; b++) {
                names.add(String.valueOf((char)b));
                if (b < 127) all.append((char)b);
            }
            names.add(all.toString());
            names.add("a\0x\nb\r\033d\177");
            names.add("Lucene90FieldsIndexIdx");
            names.add("Lucene90FieldsIndexIdx\0x");
            for (int i = 0; i < names.size(); i++) {
                var name = names.get(i);
                var file = String.format(Locale.ROOT, "%03d", i);
                try (var out = dir.createOutput(file, IOContext.DEFAULT)) {
                    CodecUtil.writeHeader(out, name, -7);
                    CodecUtil.writeFooter(out);
                }
                try (var in = dir.openChecksumInput(file, IOContext.DEFAULT)) {
                    if (CodecUtil.checkHeader(in, name, -7, -7) != -7) throw new AssertionError();
                    CodecUtil.checkFooter(in);
                }
            }
            int rejected = 0;
            for (String bad : List.of("a".repeat(128), "\u0080", "\u00ff", "\u4e2d", "\ud83c\udf0e")) {
                try (var mem = new ByteBuffersDirectory(); var out = mem.createOutput("bad", IOContext.DEFAULT)) {
                    try {
                        CodecUtil.writeHeader(out, bad, 0);
                        throw new AssertionError("accepted invalid header name");
                    } catch (IllegalArgumentException expected) { rejected++; }
                }
            }
            System.out.println("Lucene protocol " + names.size() + " accepted, " + rejected + " rejected");
        }
    }

    static void inspect(Path dir) throws Exception {
        try (var fs = FSDirectory.open(dir)) {
            try (var check = new CheckIndex(fs)) {
                check.setThreadCount(1);
                if (!check.checkIndex().clean) throw new AssertionError("CheckIndex");
            }
            try (var reader = DirectoryReader.open(fs)) {
                if (reader.numDocs() != 11 || reader.maxDoc() != 12 || reader.leaves().size() != 3)
                    throw new AssertionError("unexpected record count");
                System.out.printf("Lucene %s clean, docs=%d maxDoc=%d leaves=%d%n",
                    dir.getFileName(), reader.numDocs(), reader.maxDoc(), reader.leaves().size());
            }
        }
    }

    // Named, checksum-protected envelopes for the public rule comparison.
    // The assigned names are data only. Use ordinal numbers for paths.
    static void envelopes(Path source, Path target) throws Exception {
        var names = Files.readAllLines(source);
        if (names.size() != 123 || new HashSet<>(names).size() != names.size())
            throw new IllegalArgumentException("unexpected registry");
        try (var dir = FSDirectory.open(Files.createDirectory(target))) {
            int ordinal = 0;
            for (String name : names) {
                String file = String.format(Locale.ROOT, "L%03d", ++ordinal);
                byte[] body = new byte[6021];
                Arrays.fill(body, (byte) ordinal);
                try (var out = dir.createOutput(file, IOContext.DEFAULT)) {
                    CodecUtil.writeHeader(out, name, 3);
                    out.writeBytes(body, body.length);
                    CodecUtil.writeFooter(out);
                }
                try (var in = dir.openChecksumInput(file, IOContext.DEFAULT)) {
                    CodecUtil.checkHeader(in, name, 3, 3);
                    byte[] got = new byte[body.length];
                    in.readBytes(got, 0, got.length);
                    if (!Arrays.equals(got, body)) throw new AssertionError(file);
                    CodecUtil.checkFooter(in);
                }
            }
            System.out.println("Lucene independent envelopes " + ordinal);
        }
    }

    // Distinct user codec names with independent, positive version fields.
    // Do not treat these as a real posting list or index file.
    static void variants(Path source, Path target) throws Exception {
        var rows = Files.readAllLines(source);
        if (rows.size() != 5) throw new IllegalArgumentException("expected five variants");
        try (var dir = FSDirectory.open(Files.createDirectory(target))) {
            int i = 0;
            for (var row : rows) {
                String[] fields = row.split(" ", 2);
                int version = Integer.parseInt(fields[0]);
                String name = fields[1];
                String file = "V" + (++i);
                byte[] payload = new byte[6021];
                Arrays.fill(payload, (byte) i);
                try (var stream = dir.createOutput(file, IOContext.DEFAULT)) {
                    CodecUtil.writeHeader(stream, name, version);
                    stream.writeBytes(payload, payload.length);
                    CodecUtil.writeFooter(stream);
                }
                try (var in = dir.openChecksumInput(file, IOContext.DEFAULT)) {
                    CodecUtil.checkHeader(in, name, version, version);
                    byte[] check = new byte[payload.length];
                    in.readBytes(check, 0, check.length);
                    if (!Arrays.equals(payload, check)) throw new AssertionError(file);
                    CodecUtil.checkFooter(in);
                }
            }
            System.out.println("Lucene independent variants " + i);
        }
    }

    public static void main(String[] args) throws Exception {
        if (!"1".equals(System.getenv("DRE_REMOTE_LAB"))) throw new IllegalStateException("remote lab only");
        if (args.length == 3 && args[0].equals("envelopes")) {
            envelopes(Path.of(args[1]), Path.of(args[2]));
        } else if (args.length == 3 && args[0].equals("variants")) {
            variants(Path.of(args[1]), Path.of(args[2]));
        } else if (args.length == 2 && args[0].equals("create")) {
            Path root = Files.createDirectory(Path.of(args[1]));
            protocol(root);
            write(root, false);
            write(root, true);
        } else if (args.length > 1 && args[0].equals("check")) {
            for (int i = 1; i < args.length; i++) inspect(Path.of(args[i]));
        } else throw new IllegalArgumentException("create, check, envelopes or variants");
    }
}
