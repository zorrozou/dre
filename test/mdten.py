"""Linux MD RAID10, physical row construction independent of logical reader."""
from pathlib import Path
import hashlib
import itertools
import json
import os
import struct
import sys
import tempfile

from acceptance import record
from md import examine
from mdread import graph, rejected
from storage import storage_job

UNIT = 4096


def encode(width, near, far, offset, groups, runs=4):
    # Lay out the primary copies like a single tape folded into rows.
    # Secondary bands are whole-row rotations within the given slot groups.
    assert sum(groups) == width and width*runs % near == 0
    primary = [n for n in range(width*runs//near) for _ in range(near)]
    base = [primary[i:i+width] for i in range(0, len(primary), width)]
    disk_rows = []
    order = itertools.product(range(far),range(runs))
    if offset:
        order = [(k, j) for j in range(runs) for k in range(far)]
    for k, j in order:
        row = []
        for length in groups:
            section = base[j][len(row):len(row)+length]
            shift = k*near % length
            row.extend(section[-shift:] + section[:-shift])
        disk_rows.append(row)
    media = bytearray(hashlib.shake_256(b"ten-reference").digest((max(primary)+1)*UNIT))
    body = record()
    start = UNIT-49
    media[start:start+len(body)] = body
    logical = [media[i:i+UNIT] for i in range(0, len(media), UNIT)]
    disks = [bytearray().join(logical[n] for n in col) for col in zip(*disk_rows)]
    owners = [set() for _ in logical]
    for row in disk_rows:
        for slot, chunk in enumerate(row):
            owners[chunk].add(slot)
    assert all(len(s)==near*far for s in owners)
    return disks, owners, bytes(media), body, start


def compare(root, report, data, losses, *, rebuilt=0, zero=0, read_offset=0):
    chunks = []
    gaps = []
    prev = 0
    for start, end in sorted(losses):
        assert prev <= start < end <= len(data)
        chunks.append(data[prev:start])
        if gaps and gaps[-1][1] == start:
            gaps[-1] = gaps[-1][0],end
        else:
            gaps.append((start,end))
        prev = end
    chunks.append(data[prev:])
    hashed = hashlib.sha256(b"".join(chunks)).digest()
    # The byte strings are relative to the read window. The engine records
    # missing intervals relative to the whole storage view.
    lost = hashlib.sha256(b"".join(struct.pack(">QQ",read_offset+a,b-a) for a,b in gaps)).digest()
    path = root/"work"/("job-"+report["summary"]["job_id"])/"state.json"
    state = json.loads(path.read_text())["body"]
    assert state["source_digest"] == hashlib.sha256(hashed+lost).hexdigest()
    cov = report["coverage"]
    missing = sum(b-a for a,b in gaps)
    assert cov["missing"] == missing and cov["direct"] == len(data)-missing-rebuilt-zero
    assert cov.get("rebuilt",0) == rebuilt and cov.get("known_zero",0) == zero


def placements(exe):
    cases = [
        (3,2,1,False,[3]), (4,2,1,False,[4]), (6,3,1,False,[6]),
        (4,1,2,False,[4]), (5,1,2,True,[5]), (4,1,2,True,[4]),
        (5,1,2,False,[2,3]), (6,1,3,True,[3,3]),
        (4,2,2,False,[4]), (6,2,2,True,[6]),
    ]
    tested = intact = loss = 0
    pair = {}
    for width, near, far, offset, groups in cases:
        layout = near | far<<8 | int(offset)<<16 | (2<<17 if len(groups)>1 else 0)
        blocks, owners, ref, body, at = encode(width,near,far,offset,groups)
        for absent in [(),(0,),*itertools.combinations(range(width),2)]:
            with tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                g = graph(root,blocks,0,level=10,layout=layout,unit=UNIT,absent=absent)
                if not absent:
                    info = examine(Path(g["members"][0]["path"]))
                    assert "raid10" in info and "Chunk Size" in info
                r, out = storage_job(exe,root,g,["--window",997,"--driver","lucene","--allow-partial"],replay=not absent)
                assert r["assemblies"][0]["length"] == len(ref)
                lost = [(n*UNIT,(n+1)*UNIT) for n,slots in enumerate(owners) if slots.issubset(absent)]
                compare(root,r,ref,lost)
                fallbacks = sum(bool(s.intersection(absent)) and bool(s.difference(absent)) for s in owners)
                assert r["coverage"].get("fallback",0) == fallbacks*UNIT
                if not any(a<at+len(body) and b>at for a,b in lost):
                    assert out == [body], (layout,absent,r["summary"])
                    intact += 1
                else:
                    assert out != [body]
                    for rec,payload in zip(r.get("receipts") or [], out):
                        pos = rec["logical"]["offset"]
                        assert payload == body[pos:pos+len(payload)]
                    loss += 1
                if width==4 and near==2 and far==1 and len(absent)==2:
                    pair[absent] = r["coverage"]["missing"]
                tested += 1
    assert pair[(0,1)] == 4*UNIT and pair[(0,2)] == 0
    print("MD RAID10",len(cases),"layouts",tested,"volume and gap hashes, target intact/affected",intact,loss,flush=True)


def failures(exe):
    # Disk 1 at row 4 and disk 0 at row 0 are both copies of logical chunk 0.
    for kind in ("conflict","gap","stale","bad-group","bad-flags","bad-unit"):
        blocks, owners, ref, body, at = encode(4,1,2,False,[4])
        layout = 0x201
        holes,params = {},{}
        if kind in ("conflict","stale"):
            blocks[1][4*UNIT+217] ^= 1
        if kind == "gap":
            holes = {1:[(4*UNIT+200,45)],0:[(212,78)]}
        if kind == "stale":
            params = {1:dict(events=36)}
        if kind=="bad-group":
            layout |= 1<<17
        if kind=="bad-flags":
            layout |= 1<<19
        with tempfile.TemporaryDirectory() as tmp:
            root=Path(tmp)
            g=graph(root,blocks,len(ref),level=10,layout=layout,unit=6144 if kind=="bad-unit" else UNIT,
                    holes=holes,params=params)
            if kind.startswith("bad-"):
                rejected(exe,root,g)
                continue
            r,out=storage_job(exe,root,g,["--window",619,"--driver","lucene"])
            losses = {"conflict":[(217,218)],"gap":[(212,245)],"stale":[]}[kind]
            compare(root,r,ref,losses)
            assert out == [body]
            if kind=="conflict":
                assert r["coverage"]["conflict"]==1
                conflict = r["coverage"]["evidence"][0]["derivation"]
                assert conflict["method"]=="mirror-conflict"
                p,q = conflict["inputs"]
                assert (p["slot"],q["slot"])==(0,1) and q["physical"]-p["physical"]==4*UNIT
            if kind=="gap":
                assert r["coverage"]["fallback"]==57
            if kind=="stale":
                assert r["coverage"]["fallback"]==8*UNIT
    print("MD RAID10 one-byte conflict, intersecting gaps, stale copy, invalid geometries passed",flush=True)


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or os.geteuid()==0:
        raise SystemExit("Requires isolated non-root remote lab")
    exe=Path(sys.argv[1]).resolve()
    failures(exe)
    placements(exe)
