"""FS05 cases keyed by production registry name, not version or sample directory order."""
# Representative target is a LIVE, uniquely identifiable stream beneath a known
# directory. Coordinates mark required metadata in these disposable samples only.
# Ranges are declared missing in a virtual read view. Never edit the source.
# Btrfs and F2FS have redundant headers. The OverlayFS primary is the manifest.
# JFFS2 starts the fixture with the marker and the first directory entry.
CASES = {
    "btrfs": ("home/report", "", [(65536, 4096), (64 << 20, 4096)]),
    "cramfs": ("docs/sub/name", "", [(512, 76)]),
    "erofs": ("tree/item2", "", [(1024, 128)]),
    "exfat": ("project/pieces.dat", "", [(0, 4096), (12*4096, 4096)]),
    "ext4": ("project/alive", "", [(1024, 1024)]),
    "f2fs": ("archive/原件-💾", "", [(1024, 256), (4096+1024, 256)]),
    "fat": ("project/pieces.dat", "", [(0, 512)]),
    "hfsplus": ("Box/Folder/A", "resource", [(1024, 512)]),
    "iso9660": ("FILES/MULTI.BIN;1", "", [(16*2048, 2048)]),
    "jffs2": ("folder/written.bin", "", [(12, 40)]),
    "ntfs": ("project/alive", "", [(0, 512)]),
    "overlay": ("cfg/new", "", [(0, 1)]),
    "romfs": ("tree/file09", "", [(0, 32)]),
    "squashfs": ("docs/body", "", [(0, 96)]),
    "udf": ("docs/base", "", [(32768, 2048)]),
    "xfs": ("project/alive", "", [(0, 512)]),
}
