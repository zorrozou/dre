// Optional test producer. Only the two public Hadoop client APIs below
// operate on the supplied synthetic data. No filesystem client is opened.
import java.io.*;
import java.nio.ByteBuffer;
import org.apache.hadoop.hdfs.server.datanode.BlockMetadataHeader;
import org.apache.hadoop.util.DataChecksum;

class HdfsUnits {
    public static void main(String[] args) throws IOException {
        byte[] raw = System.in.readNBytes(1048577);
        if (raw.length == 0 || raw.length > 1048576) throw new IOException("fixture size");
        DataOutputStream out = new DataOutputStream(System.out);
        for (DataChecksum.Type type : new DataChecksum.Type[]{DataChecksum.Type.CRC32, DataChecksum.Type.CRC32C}) {
            for (int size : new int[]{512, 1024, 4096}) {
                DataChecksum checksum = DataChecksum.newDataChecksum(type, size);
                byte[] sums = new byte[4 * ((raw.length + size - 1) / size)];
                checksum.calculateChunkedSums(raw, 0, raw.length, sums, 0);
                ByteArrayOutputStream record = new ByteArrayOutputStream();
                DataOutputStream file = new DataOutputStream(record);
                BlockMetadataHeader.writeHeader(file, checksum);
                file.write(sums);
                file.flush();
                byte[] meta = record.toByteArray();
                DataInputStream check = new DataInputStream(new ByteArrayInputStream(meta));
                DataChecksum reader = BlockMetadataHeader.readHeader(check).getChecksum();
                reader.verifyChunkedSums(ByteBuffer.wrap(raw), ByteBuffer.wrap(check.readAllBytes()), "test", 0);
                out.writeInt(meta.length);
                out.write(meta);
            }
        }
        out.flush();
    }
}
