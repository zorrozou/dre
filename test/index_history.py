"""ET08q. Verified deleted subdirectories under an indexed parent."""
from pathlib import Path
import sys

from directory import exercise, identity, make
from directoryhistory import HISTORY, fix_record, records
from dirintervals import upgrade
from dirsequence import releases
from extmeta import crc, inode, inode_seed, put16, put32, u16, u32
from historical import fix_log_tag, physical_pages
from index_root import root_position, sign_root
from xfsdevices import require_lab


def check(exe, prev, size):
    raw, truth = make(size, "parent-index")
    extra = {("11", "2", b"lost+found")}
    new = {x for x in truth if x[2].startswith(b"removed-")}
    missing = {x[2] for x in new}
    assert len(new) == len(missing) == 3
    plain, _ = exercise(exe, raw)
    assert identity(plain) == (truth-new) | extra
    observed, (stats, tree) = exercise(exe, raw, HISTORY, browse=True, retry=True, history_version=5)
    assert observed["status"] == "completed", observed.get("issues")
    assert identity(observed) == truth | extra
    assert not stats["generated"] and not stats["detached"]
    paths = {p["display_path"] for p in tree}
    assert all("archive/"+s.decode()+"/member.dat" in paths for s in missing)
    short, _ = exercise(exe, raw, HISTORY, live=False)
    assert identity(short) == new | {x for x in truth if x[2] == b"member.dat"}
    striped, _ = exercise(exe, raw, HISTORY, members=True, retry=True)
    assert striped == observed

    if prev:
        prior, _ = exercise(prev, raw, HISTORY, history_version=3)
        assert prior["status"] == "partial" and identity(prior) == identity(plain)
        assert not releases(prior)
        print("prior indexed", size, len(identity(prior)), len(identity(observed)), flush=True)

    at, owner = root_position(plain)
    start = inode(raw, owner)
    pages = []
    assert u16(raw, start+46) == 0 and u16(raw, start+42) <= 4
    for i in range(u16(raw, start+42)):
        offset = start+52+12*i
        first, count = u32(raw, offset+8), u16(raw, offset+4)
        assert not u16(raw, offset+6) and u32(raw, offset) == len(pages)
        pages.extend(range(first, first+count))
    count = u16(raw, at+34)
    assert pages[0]*size == at and len(pages) == count+1
    assert {u32(raw, at+36+8*i) for i in range(count)} == set(range(1, count+1))
    mapping, commits = records(raw, size)
    journal = physical_pages(raw)
    used = set()
    assert releases(observed).keys() == missing
    for name, entry in releases(observed).items():
        parent = observed["pages"][entry["page"]]
        j = parent["journal"]
        home = observed["pages"][j["home_page"]]
        proof = j["index"]
        root = observed["pages"][proof["root_page"]]
        assert root["owner"] == home["owner"] == parent["owner"] == str(owner)
        assert root["generation"] == home["generation"] == parent["generation"]
        assert home["kind"] == "leaf" and at == root["offset"] and root["kind"] == "index-root"
        assert proof["leaf_count"] == count and 1 <= proof["logical_leaf"] <= count
        block = pages[proof["logical_leaf"]]
        assert block*size == home["offset"]
        seq = proof["root_sequence"]
        gaps = (proof.get("empty_before", 0), j.get("verified_between", 0), proof.get("empty_tail", 0))
        assert sum(gaps) <= 16 and seq+1+gaps[0] == j["sequence"]
        assert j["sequence"]+1+gaps[1] == j["release_sequence"] == max(commits)-gaps[2]
        extra = set(range(seq+1, max(commits)+1)) - {j["sequence"], j["release_sequence"]}
        assert len(extra) == sum(gaps) and extra <= commits.keys()
        assert not extra.intersection(order for order, _ in mapping)
        before, after = parent["offset"], j["after_offset"]
        assert before == mapping[j["sequence"], block][2] == size*journal[j["log_block"]]
        assert after == mapping[j["release_sequence"], block][2]
        pos = proof["root_offset"]
        assert pos == mapping[seq, pages[0]][2] == size*journal[proof["root_log_block"]]
        assert raw[pos:pos+size] == raw[at:at+size]
        assert raw[after:after+size] == raw[block*size:(block+1)*size]
        address = entry["offset"]
        assert before <= address < before+size
        assert raw[address+7] == 2 and raw[address+8:address+8+raw[address+6]] == name
        release = entry["release"]
        child = observed["pages"][release["root_page"]]
        assert entry["object"] == child["owner"] == str(u32(raw, address))
        assert child["parent"] == str(owner) and child["state"] == "released"
        no = int(child["owner"])
        table, slot = divmod(inode(raw, no), size)
        for tx, key in [(j["sequence"], "before_record"), (j["release_sequence"], "after_record")]:
            assert release[key] == mapping[tx, table][2]+slot
            assert str(u32(raw, release[key]+100)) == child["generation"]
        used.add(block)
    print("ET08q indexed", size, count, len(used), len(new), len(identity(observed)), flush=True)
    return raw, plain, observed

def faults(exe, raw, plain, report):
    size = 4096
    seen = set()
    named = releases(report)
    first = named[b"removed-0"]
    page = report["pages"][first["page"]]
    j = page["journal"]
    before, after = j["sequence"], j["release_sequence"]
    index = j["index"]
    then, owner = root_position(report)
    parent = inode(raw, owner)
    root_seq = index["root_sequence"]
    m, commits = records(raw, size)
    child = int(first["object"])

    def check(label, buf, keep=(), *args):
        r, _ = exercise(exe, buf, HISTORY, *args)
        assert r["status"] == "partial" and r.get("issues"), label
        assert releases(r).keys() == set(keep), (label, releases(r).keys())
        assert identity(r) == identity(plain) | {x for x in identity(report) if x[2] in keep}
        assert label not in seen
        seen.add(label)

    for seq in (root_seq, before, after):
        check(("gap", seq), raw, (), "--gap", f"{commits[seq]}:1")
    for field, pos in (("root", index["root_offset"]), ("old", page["offset"]), ("new", j["after_offset"])):
        check(("page", field), raw, (), "--gap", f"{pos+100}:1")

    for seq in (root_seq, before, after):
        data = bytearray(raw)
        desc, tag, pos = m[seq, parent//size]
        addr = pos+parent%size
        data[addr+60] ^= 1
        fix_record(data, owner, addr)
        fix_log_tag(data, desc, tag, pos)
        check(("mapped", seq), data)

    data = bytearray(raw)
    desc, tag, pos = m[root_seq, then//size]
    put32(data, pos+36, u32(data, pos+44))
    sign_root(data, pos, size, owner)
    fix_log_tag(data, desc, tag, pos)
    check("repeated root page", data)

    # A second, otherwise intact leaf contradicts the first. Recalculate
    # both nested checksums. Do not publish a name before visiting it.
    other = next(x for x in named.values() if x["page"] != first["page"])
    sibling = report["pages"][other["page"]]
    neighbor = report["pages"][sibling["journal"]["home_page"]]["offset"]//size
    for seq, mode in ((before, "crc"), (after, "crc"), (before, "number"), (before, "name"),
                      (before, "malformed"), (after, "disagreement")):
        data = bytearray(raw)
        desc, tag, pos = m[seq, neighbor]
        addr = other["offset"]
        if mode == "crc":
            data[pos+size-1] ^= 1
        else:
            if mode == "number":
                put32(data, addr, child)
            if mode == "name":
                assert data[addr+6] == len(b"removed-0")
                data[addr+8:addr+17] = b"removed-0"
            if mode == "malformed":
                put16(data, addr+4, 0)
            if mode == "disagreement":
                data[pos+8] ^= 1
            put32(data, pos+size-4, crc(data[pos:pos+size-12], inode_seed(raw, owner)))
        fix_log_tag(data, desc, tag, pos)
        check(("sibling", seq, mode), data)

    # Losing one child's independent witness affects only that child.
    for name, row in named.items():
        number = int(row["object"])
        data = bytearray(raw)
        table, slot = divmod(inode(raw, number), size)
        desc, tag, pos = m[before, table]
        data[pos+slot+144] ^= 1
        fix_record(data, number, pos+slot)
        fix_log_tag(data, desc, tag, pos)
        check(("child", name), data, named.keys()-{name})
    print("ET08q evidence", len(seen)-len(named), len(named), flush=True)

if __name__ == "__main__":
    require_lab()
    binary = Path(sys.argv[1]).resolve()
    prior = Path(sys.argv[2]).resolve() if len(sys.argv) > 2 else None
    for block_size in (1024, 2048, 4096):
        image, base, result = check(binary, prior, block_size)
    faults(binary, image, base, result)
    if prior:
        upgrade(prior, binary, image, prior_version=3)
