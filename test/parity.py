"""Independent RAID5/6 generation, whole-volume hashing and output checks."""
from pathlib import Path
import hashlib
import itertools
import json
import os
import sys
import tempfile

from acceptance import record, cli
from md import START
from mdread import graph
from storage import storage_job, gpt_ext4_disk

K = 1024


def positions(level, layout, n, stripe):
    # An independent layout table. The output is logical -> physical order.
    if level == 5 or 16 <= layout <= 20:
        m = n if level == 5 else n-1
        mode = layout % 16
        p = [m-1-stripe%m, stripe%m, m-1-stripe%m, stripe%m, 0, m-1][mode]
        q = None if level == 5 else n-1
        order = list(range(m))
        order.remove(p)
        if mode in (2,3):
            order = order[p:] + order[:p]
    else:
        if layout in (0,2,10):
            p = n-1-stripe%n
        elif layout in (1,3,8):
            p = stripe%n
        elif layout == 9:
            p = n-1-(stripe+1)%n
        elif layout == 4:
            p = 0
        elif layout == 5:
            p = n-2
        else:
            raise ValueError(layout)
        q = (p-1 if layout == 10 else p+1) % n
        order = sorted(set(range(n)) - {p,q})
        if layout in (2,3,10):
            start = (p+(1 if layout == 10 else 2)) % n
            order = sorted(order, key=lambda i:(i-start)%n)
    return order, p, q


def encode(volume, level, layout, n, unit):
    count = n - (level-4)
    assert len(volume) % (unit*count) == 0
    blocks = [bytearray() for _ in range(n)]
    # Python uses a recurrence over whole byte strings, independent of
    # Go's per-slot coefficient lookup and erasure equations.
    xtime = bytes((i*2) ^ (0x11d if i >= 128 else 0) for i in range(256))
    for row in range(len(volume)//(unit*count)):
        order, p, q = positions(level, layout, n, row)
        cells = [bytes(unit) for _ in range(n)]
        parity = 0
        for k, slot in enumerate(order):
            at = (row*count+k)*unit
            cells[slot] = volume[at:at+unit]
            parity ^= int.from_bytes(cells[slot], "big")
        if level == 6:
            if layout in (8,9,10):
                inputs = cells
            else:
                inputs = [cells[i] for i in list(range(q+1,n))+list(range(q)) if i!=p]
            acc = bytes(unit)
            for data in reversed(inputs):
                acc = (int.from_bytes(acc.translate(xtime),"big") ^ int.from_bytes(data,"big")).to_bytes(unit,"big")
            cells[q] = acc
        cells[p] = parity.to_bytes(unit,"big")
        for disk, cell in zip(blocks,cells):
            disk += cell
    return blocks


def fingerprint(root, report, data):
    # Input fingerprint combines the digest of available data and that
    # of the unavailable span list. No gaps are expected in this oracle.
    file = root / "work" / ("job-" + report["summary"]["job_id"]) / "state.json"
    state = json.loads(file.read_text())["body"]
    expected = hashlib.sha256(hashlib.sha256(data).digest()+hashlib.sha256(b"").digest()).hexdigest()
    assert state["source_digest"] == expected


def payload(n, unit, level, rows=12):
    buf = bytearray((i*79+(i>>7)*19+11)%253 for i in range((n-level+4)*unit*rows))
    body = record()
    at = unit-2
    buf[at:at+len(body)] = body
    return bytes(buf), body


def rotations(exe, level):
    layouts = list(range(6))
    if level == 6:
        layouts += [8,9,10,16,17,18,19,20]
    n = 4 if level == 5 else 5
    unit = 512
    ref,body = payload(n, unit, level)
    tested = 0
    methods = set()
    for layout in layouts:
        disks = encode(ref,level,layout,n,unit)
        for absent in [(), *list(itertools.combinations(range(n),level-4))]:
            with tempfile.TemporaryDirectory() as tmp:
                root=Path(tmp)
                g=graph(root,disks,len(ref),level=level,layout=layout,unit=unit,absent=absent)
                r, bodies=storage_job(exe,root,g,["--driver","lucene","--window",257],replay=layout==2)
                s=r["summary"]
                assert s["status"]=="completed" and bodies==[body], (level,layout,absent,s)
                cov=r["coverage"]
                assert cov["missing"]==0 and cov["direct"]+cov["rebuilt"]==len(ref)
                expected=0
                for stripe in range(12):
                    order,_,_=positions(level,layout,n,stripe)
                    expected+=len(set(order).intersection(absent))*unit
                assert cov["rebuilt"]==expected, (layout,absent,cov)
                fingerprint(root,r,ref)
                for e in cov.get("evidence",[]):
                    assert e["state"]=="rebuilt" and not e.get("source_id")
                    proof=e["derivation"]
                    assert len(proof["inputs"])==n
                    assert [x["slot"] for x in proof["inputs"] if x["state"]=="missing"]==list(absent)
                    assert sum(x["role"]=="target" for x in proof["inputs"])==1
                    methods.add(proof["method"])
                tested+=1
    assert methods==({"raid-p"} if level==5 else {"raid-p","raid-q","raid-pq"})
    print("MD RAID%d"%level,len(layouts),"layouts",tested,"whole-volume fingerprints and file bodies passed",flush=True)


def scenario13(exe):
    # First stripe in the three-slot left-symmetric array is A / B / P.
    # Read the last 32 KiB of A and 64 KiB of B. B is absent. P loses
    # its last 16 KiB. The same damage must not erase readable A bytes.
    unit = 64*K
    buf = bytes((i*7+(i>>4))%251 for i in range(unit*2))
    chunks=encode(buf,5,2,3,unit)
    for dirty in (False,True):
        with tempfile.TemporaryDirectory() as tmp:
            root=Path(tmp)
            g=graph(root,chunks,len(buf),level=5,layout=2,unit=unit,absent=[1],
                    clean=not dirty,holes={2:[(48*K,16*K)]})
            r,bodies=storage_job(exe,root,g,["--driver","lucene","--read",f"{32*K}:{96*K}"])
            stats=r["coverage"]
            counts=tuple(stats[k]//K for k in ("direct","rebuilt","missing"))
            assert counts==((32,0,64) if dirty else (32,48,16)), stats
            assert not bodies and r["summary"]["status"]=="partial"
            assert r["summary"]["gaps"]==[dict(offset=(64 if dirty else 112)*K,
                                                 length=(64 if dirty else 16)*K)]
            print("MD RAID5", "dirty" if dirty else "clean", "96 KiB direct/rebuilt/missing", counts, flush=True)


def damage(exe):
    unit=4096
    n=5
    ref,body=payload(n,unit,6,rows=3)
    for mode in ("checked","third","flip-q","flip-p","no-permission","dirty"):
        chunks=encode(ref,6,2,n,unit)
        holes={}
        absent=[2]
        if mode in ("third","no-permission"):
            absent=[2,3]
            holes={4:[(512,257)]}
        elif mode=="flip-q":
            chunks[0][1000]^=0x92
        elif mode=="flip-p":
            absent=[]
            chunks[4][1000]^=0x92
        with tempfile.TemporaryDirectory() as tmp:
            root=Path(tmp)
            g=graph(root,chunks,len(ref),level=6,layout=2,unit=unit,absent=absent,
                    holes=holes,clean=mode!="dirty")
            opts=["--driver","lucene","--window",2149]
            if mode!="no-permission":
                opts.append("--allow-partial")
            r,bodies=storage_job(exe,root,g,opts)
            cov=r["coverage"]
            s=r["summary"]
            assert cov["direct"]+cov["missing"]+cov["rebuilt"]==len(ref)
            if mode=="checked":
                assert bodies==[body]
                assert any(e["derivation"]["method"]=="raid-pq-checked" for e in cov["evidence"])
                fingerprint(root,r,ref)
            elif mode=="dirty":
                assert cov["rebuilt"]==0 and cov["missing"]>0 and s["status"]=="partial"
            elif mode in ("third","no-permission"):
                assert cov["missing"]==514
                assert s["gaps"]==[dict(offset=slot*unit+512,length=257) for slot in (1,2)]
                assert s["written"]==(0 if mode=="no-permission" else len(body)-257),s
                assert s["status"]=="partial"
            else:
                assert cov["conflict"]==cov["missing"]==3
                assert s["gaps"]==[dict(offset=slot*unit+1000,length=1) for slot in range(3)]
                assert s["written"]==len(body)-1
            for receipt,data in zip(r["receipts"] or [],bodies):
                off=receipt["logical"]["offset"]
                assert body[off:off+len(data)]==data
    print("MD RAID6 P/Q agreement, contradictory checks, extra fault, dirty state and partial grants passed",flush=True)


def filesystem(exe):
    # Layout 5 has two data slots followed by P and Q. Supply only the
    # two parity devices and verify the whole selected filesystem view.
    raw,body=gpt_ext4_disk()
    unit=65536
    chunks=encode(raw,6,5,4,unit)
    with tempfile.TemporaryDirectory() as tmp:
        root=Path(tmp)
        g=graph(root,chunks,len(raw),level=6,layout=5,unit=unit,absent=[0,1],
                span=len(chunks[0])+2*START)
        r,bodies=storage_job(exe,root,g,["--driver","ext4","--driver","lucene",
                           "--partition",1,"--max-write",len(body)])
        assert bodies==[body],r["summary"]
        s=r["summary"]
        assert s["status"]=="completed" and s["coalesced_deliveries"]==1
        cov=r["coverage"]
        assert cov["rebuilt"]==32<<20 and cov["missing"]==cov["direct"]==0
        assert len(r["candidates"])==2
        for item in r["candidates"]:
            for e in item["content"]:
                assert e["state"]=="rebuilt" and e["derivation"]["method"]=="raid-pq"
                assert [i.get("source_id") for i in e["derivation"]["inputs"]]==[None,None,"leaf2","leaf3"]
        print("MD RAID6 parity-only GPT -> 32 MiB ext4 -> deleted Lucene, one verified output passed",flush=True)


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or os.geteuid()==0:
        raise SystemExit("Requires isolated non-root remote lab")
    exe=Path(sys.argv[1]).resolve()
    scenario13(exe)
    damage(exe)
    filesystem(exe)
    for level in (5,6):
        rotations(exe,level)
