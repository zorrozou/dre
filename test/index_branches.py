"""ET08u. Historical child names, one internal HTree level, complete log."""
from pathlib import Path
import struct
import sys

from directory import exercise, identity, make
from directoryhistory import HISTORY, records
from dirintervals import upgrade
from dirsequence import releases
from extmeta import crc, inode, put32, u16, u32
from historical import physical_pages
from index_empty import rebuild
from index_nodes import sign_node
from index_root import root_position
from xfsdevices import require_lab

LIMIT = ("--max-candidates", "32768")


def positions(raw, size, number):
    pos = inode(raw, number)
    assert u16(raw, pos+46) == 0 and 1 <= u16(raw, pos+42) <= 4
    blocks = []
    for i in range(u16(raw, pos+42)):
        base = pos+52+12*i
        assert u32(raw, base) == len(blocks) and not u16(raw, base+6)
        start, count = u32(raw, base+8), u16(raw, base+4)
        assert 0 < count < 32768
        blocks.extend(range(start, start+count))
    assert len(blocks) == len(set(blocks)) == u32(raw, pos+4)//size
    return blocks


def verify(raw, size, report, missing):
    log = physical_pages(raw)
    versions, commits = records(raw, size)
    layout, before, release = sorted({k for k, _ in versions})
    where, owner = root_position(report)
    blocks = positions(raw, size, owner)
    assert where == blocks[0]*size and raw[where+30] == 1
    nodes = [u32(raw, where+36+8*i) for i in range(u16(raw, where+34))]
    assert len(nodes) >= 2
    named = releases(report)
    assert set(named) == missing
    used = set()
    for name, item in named.items():
        page = report["pages"][item["page"]]
        j = page["journal"]
        proof = j["index"]
        assert proof["root_sequence"] == layout
        assert (j["sequence"], j["release_sequence"]) == (before, release)
        assert before-layout-1 == proof.get("empty_before", 0)
        assert release-before-1 == j.get("verified_between", 0)
        assert max(commits)-release == proof.get("empty_tail", 0)
        assert report["pages"][proof["root_page"]]["offset"] == where
        assert proof["root_offset"] == versions[layout, blocks[0]][2] == log[proof["root_log_block"]]*size
        branches = proof["interior"]["nodes"]
        assert [x["logical"] for x in branches] == nodes
        leaf = proof["logical_leaf"]
        used.add(proof["logical_node"])
        routed = []
        for node in branches:
            idx = node["logical"]
            assert node["sequence"] == layout
            home = blocks[idx]*size
            at = versions[layout, blocks[idx]][2]
            assert home == node["home_offset"]
            assert at == node["offset"] == size*log[node["log_block"]]
            assert raw[at:at+size] == raw[home:home+size]
            children = [u32(raw, at+12+8*n) for n in range(u16(raw, at+10))]
            assert children == node["leaves"]
            assert (leaf in children) == (idx == proof["logical_node"])
            routed.extend(children)
        assert len(routed) == proof["leaf_count"]
        assert sorted(routed+nodes) == list(range(1, len(blocks)))
        block = blocks[leaf]
        assert report["pages"][j["home_page"]]["offset"] == block*size
        assert versions[before, block][2] == page["offset"] == size*log[j["log_block"]]
        assert versions[release, block][2] == j["after_offset"]
        assert page["offset"] <= item["offset"] < page["offset"]+size
        pos = item["offset"]
        assert raw[pos+7] == 2 and raw[pos+8:pos+8+raw[pos+6]] == name
        child = int(item["object"])
        assert u32(raw, pos) == child
        witness = item["release"]
        ref = report["pages"][witness["root_page"]]
        assert ref["owner"] == item["object"] and ref["parent"] == str(owner)
        table, slot = divmod(inode(raw, child), size)
        for seq, field in ((before, "before_record"), (release, "after_record")):
            assert witness[field] == versions[seq, table][2]+slot
            assert u32(raw, witness[field]+100) == int(ref["generation"])
    assert used == set(nodes)
    return blocks, nodes, versions, layout, owner


def sign_tag(raw, size, loc):
    desc, tag, page = loc
    seed = crc(raw[1024+104:1024+120])
    key = crc(raw[desc+8:desc+12], seed)
    struct.pack_into(">I", raw, tag+12, crc(raw[page:page+size], key))
    end = desc+size
    struct.pack_into(">I", raw, end-4, 0)
    struct.pack_into(">I", raw, end-4, crc(raw[desc:end], seed))


def faults(exe, raw, size, plain, report, missing):
    blocks, nodes, versions, layout, owner = verify(raw, size, report, missing)
    tests = 0

    def reject(image, *extra):
        nonlocal tests
        doc, _ = exercise(exe, image, HISTORY, *LIMIT, *extra)
        assert doc["status"] == "partial" and doc.get("issues")
        assert not releases(doc) and identity(doc) == identity(plain)
        tests += 1

    # A missing historical index page must not be replaced by its
    # intact home version. Re-sign the outer log tag separately.
    for idx in nodes:
        loc = versions[layout, blocks[idx]]
        at = loc[2]
        reject(raw, "--gap", f"{at+12}:1")
        data = bytearray(raw)
        data[at+size-1] ^= 1
        sign_tag(data, size, loc)
        reject(data)
        data = bytearray(raw)
        put32(data, at+12, u32(data, at+20))
        sign_node(data, at, size, owner)
        sign_tag(data, size, loc)
        reject(data)
        data = bytearray(raw)
        a, b = u32(data, at+12), u32(data, at+20)
        put32(data, at+12, b)
        put32(data, at+20, a)
        sign_node(data, at, size, owner)
        sign_tag(data, size, loc)
        reject(data)
    unchanged = next(blocks[i] for i in range(1, len(blocks)) if i not in nodes and
                     [tx for tx, b in versions if b == blocks[i]] == [layout])
    reject(raw, "--gap", f"{versions[layout, unchanged][2]+1}:1")
    # Remove one changed page's new witness, then the layout record.
    item = next(iter(releases(report).values()))
    j = report["pages"][item["page"]]["journal"]
    reject(raw, "--gap", f"{j['after_offset']+16}:1")
    reject(raw, "--gap", f"{j['index']['root_offset']+16}:1")
    assert tests == 4*len(nodes)+3
    print("ET08u rejected", size, tests, flush=True)


def check(exe, previous, size):
    raw, truth = make(size, "parent-node-history")
    expected = truth | {("11", "2", b"lost+found")}
    gone = {x for x in truth if x[2].startswith(b"removed-")}
    names = {x[2] for x in gone}
    assert len(gone) == len(names) == 3
    plain, _ = exercise(exe, raw, *LIMIT)
    assert plain["status"] == "completed" and identity(plain) == expected-gone
    if previous:
        prior, _ = exercise(previous, raw, HISTORY, *LIMIT, history_version=5)
        assert prior["status"] == "partial" and identity(prior) == identity(plain)
        assert not releases(prior)
        print("prior branches", size, len(identity(prior)), flush=True)
        if size == 1024:
            upgrade(previous, exe, raw, prior_version=5)
    report, display = exercise(exe, raw, HISTORY, *LIMIT, retry=True, browse=size == 1024, history_version=6)
    assert report["status"] == "completed", report.get("issues")
    assert identity(report) == expected
    if display:
        stats, tree = display
        paths = {p["display_path"] for p in tree}
        assert not stats["generated"] and not stats["detached"]
        assert all("archive/"+s.decode()+"/member.dat" in paths for s in names)
    striped, _ = exercise(exe, raw, HISTORY, *LIMIT, members=True, retry=True)
    assert striped == report
    short, _ = exercise(exe, raw, HISTORY, *LIMIT, live=False)
    assert identity(short) == gone | {x for x in truth if x[2] == b"member.dat"}
    print("ET08u names", size, len(identity(plain)), len(expected), len(gone), flush=True)
    faults(exe, raw, size, plain, report, names)
    if size == 1024:
        rotated, orders, empties = rebuild(raw, size, (4, 8, 4), start=0xfffffffc, rotate=True)
        when, _ = exercise(exe, rotated, HISTORY, *LIMIT, retry=True)
        assert identity(when) == expected and len(releases(when)) == 3
        for item in releases(when).values():
            j = when["pages"][item["page"]]["journal"]
            assert [j["index"]["root_sequence"], j["sequence"], j["release_sequence"]] == orders
            assert all(node["sequence"] == orders[0] for node in j["index"]["interior"]["nodes"])
        invalid, _ = exercise(exe, rotated, HISTORY, *LIMIT, "--gap", f"{empties[0]}:1")
        assert identity(invalid) == identity(plain) and not releases(invalid)
        print("ET08u ring", len(empties), len(orders), len(releases(when)), flush=True)


if __name__ == "__main__":
    require_lab()
    binary = Path(sys.argv[1]).resolve()
    prior = Path(sys.argv[2]).resolve() if len(sys.argv) == 3 else None
    for step in (1024, 2048, 4096):
        check(binary, prior, step)
