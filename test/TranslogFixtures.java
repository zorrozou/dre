// Independent writer and reader for temporary synthetic input only.
// Compile on the classpath together with the pinned 8.17.0 test jars.
package org.elasticsearch.index.translog;

import java.nio.channels.FileChannel;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardOpenOption;
import org.elasticsearch.common.bytes.BytesArray;
import org.elasticsearch.common.bytes.BytesReference;
import org.elasticsearch.common.io.stream.BytesStreamOutput;
import org.elasticsearch.common.io.stream.StreamInput;

public final class TranslogFixtures {
    private static final String UUID = "DRE-synthetic-log-data";

    private static void build(Path root, int id, int count) throws Exception {
        Path path = root.resolve("translog-" + id + ".tlog");
        int initial;
        try (var file = FileChannel.open(path, StandardOpenOption.CREATE_NEW, StandardOpenOption.WRITE)) {
            new TranslogHeader(UUID, 11).write(file, false);
            initial = Math.toIntExact(file.position());
        }
        try (var out = new BytesStreamOutput()) {
            if (id == 6) out.setTransportVersion(org.elasticsearch.TransportVersions.V_7_17_0);
            for (int i = 0; i < count; i++) {
                int op = (id + i) % 3;
                String name = "样本" + i + "_🌲";
                long term = 5 + i % 7;
                Translog.Operation item;
                if (op == 0) {
                    item = new Translog.NoOp(i, term, "说明 " + name + "a".repeat(i % 512));
                } else if (op == 1) {
                    int length = id == 5 ? 140000 : i % 720;
                    item = new Translog.Index(name, i, term, 3,
                        new BytesArray("{\"field\":\"" + "c".repeat(length) + "\"}"),
                        i % 2 == 0 ? null : "小组", -1);
                } else {
                    item = new Translog.Delete(name, i, term, 2);
                }
                Translog.writeOperationWithSize(out, item);
            }
            Files.write(path, BytesReference.toBytes(out.bytes()), StandardOpenOption.APPEND);
        }
        try (var file = FileChannel.open(path, StandardOpenOption.READ)) {
            TranslogHeader header = TranslogHeader.read(UUID, path, file);
            if (header.getPrimaryTerm() != 11 || file.position() != initial) throw new AssertionError();
        }
        byte[] data = Files.readAllBytes(path);
        try (var in = new BufferedChecksumStreamInput(
                StreamInput.wrap(data, initial, data.length - initial), "demo")) {
            for (int i = 0; i < count; i++) {
                var entry = Translog.readOperation(in);
                if (entry.seqNo() != i || entry.primaryTerm() != 5 + i % 7) throw new AssertionError();
            }
            if (in.available() != 0) throw new AssertionError();
        }
        System.out.println("ES writer " + id + " " + count + " " + initial + " " + data.length);
    }

    public static void main(String[] args) throws Exception {
        Path root = Files.createDirectory(Path.of(args[0]));
        for (int i = 0; i < 3; i++) build(root, i, 1);
        build(root, 3, 71);
        build(root, 4, 820);
        build(root, 5, 4);
        build(root, 6, 20);
    }
}
