"""Small fixture editor for checksummed ext4 metadata, independent of DRE."""
import struct


def u16(data, off):
    return struct.unpack_from("<H", data, off)[0]


def u32(data, off):
    return struct.unpack_from("<I", data, off)[0]


def put16(data, off, value):
    struct.pack_into("<H", data, off, value)


def put32(data, off, value):
    struct.pack_into("<I", data, off, value)


def crc(data, seed=0xffffffff):
    for b in data:
        seed ^= b
        for _ in range(8):
            seed = (seed >> 1) ^ ((seed & 1)*0x82f63b78)
    return seed


def fix_super(buf):
    put32(buf, 2044, crc(buf[1024:2044]))


def seed(data):
    if u32(data, 1024+96) & 0x2000:
        return u32(data, 1024+0x270)
    return crc(data[1024+104:1024+120])


def block_size(data):
    return 1024 << u32(data, 1024+24)


def inode(data, number):
    assert 0 < number <= u32(data, 1024)
    group, index = divmod(number-1, u32(data, 1024+40))
    block = block_size(data)
    size = u16(data, 1024+88)
    stride = max(32, u16(data, 1024+254))
    off = (u32(data, 1024+20)+1)*block + group*stride
    table = u32(data, off+8)
    if stride >= 64:
        table += u32(data, off+40) << 32
    return table*block + index*size


def inode_seed(data, number):
    gen = u32(data, inode(data, number)+100)
    return crc(struct.pack("<II", number, gen), seed(data))


def fix_inode(buf, number):
    start = inode(buf, number)
    size = u16(buf, 1024+88)
    assert size >= 132 and u16(buf, start+128) >= 4
    put16(buf, start+124, 0)
    put16(buf, start+130, 0)
    value = crc(buf[start:start+size], inode_seed(buf, number))
    put16(buf, start+124, value & 65535)
    put16(buf, start+130, value >> 16)
