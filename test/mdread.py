"""Storage graph MD reads, with an independent logical reference."""
from pathlib import Path
import json
import os
import sys
import tempfile

from acceptance import cli, record
from md import disk, START, DEVICE, UUID
from storage import storage_job, gpt_ext4_disk


def graph(root, blocks, length, *, absent=(), holes=None, params=None,
          options=None, name="array", version="1.2", **kwargs):
    members = []
    n = len(blocks)
    roles = list(range(1,n)) + [0]
    for slot in range(n):
        if slot in absent:
            continue
        ident = "leaf"+str(slot)
        settings = dict(level=0, count=n, roles=roles, unit=1024, layout=0,
                        data=len(blocks[slot]))
        settings.update(kwargs)
        settings.update((params or {}).get(slot, {}))
        path = disk(root, ident, roles.index(slot), version, **settings)
        path.chmod(0o600)
        with path.open("r+b") as f:
            f.seek(settings.get("start", 0 if version in ("1.0", "0.90") else START))
            f.write(blocks[slot])
        path.chmod(0o400)
        item = dict(id=ident, path=str(path))
        if holes and slot in holes:
            item["gaps"] = [dict(offset=START+at,length=nbytes) for at,nbytes in holes[slot]]
        members.append(item)
    layer = dict(id=name,kind="md",inputs=[m["id"] for m in members[::-1]],length=length)
    if options is not None:
        layer["md"] = options
    return dict(members=members,views=[layer],target=name)


def rejected(exe, root, spec):
    work,out,plan=root/"work",root/"out",root/"plan"
    work.mkdir()
    out.mkdir()
    plan.write_text(json.dumps(spec))
    p=cli(exe,"plan","--storage",plan,"--work",work,"--output",out)
    plan.write_text(json.dumps(p))
    cli(exe,"run","--plan",plan,"--approve",p["id"],fail=True)
    assert not list(out.iterdir())


def mirror(exe):
    body=record()
    buf=(b"prefix"+body).ljust(8192,b"|")
    for mode in ("equal","fallback","disagree","missing","double","stale","wrong-event",
                 "wrong-array","wrong-size","foreign","overrule","auto"):
        with tempfile.TemporaryDirectory() as tmp:
            root=Path(tmp)
            alt=bytearray(buf)
            holes,absent,params={},[],{}
            options=dict(array=UUID.hex(),events=37)
            length=len(buf)
            if mode=="fallback":
                holes={0:[(307,99)],1:[(1031,83)]}
            if mode=="double":
                holes={0:[(307,99)],1:[(347,100)]}
            if mode in ("disagree","stale","overrule"):
                for at in (957,958,3017):
                    alt[at]^=1
            if mode=="stale":
                params[1]=dict(events=33)
            if mode=="missing":
                absent=[0]
            if mode=="wrong-event":
                options["events"]=12
            if mode=="wrong-array":
                options["array"]="f"*32
            if mode=="wrong-size":
                length-=512
            if mode=="foreign":
                params[1]=dict(ident=b"\x01"*16)
                options=None
            blocks=[buf,alt]+([buf] if mode=="overrule" else [])
            g=graph(root,blocks,length,level=1,unit=0,layout=0,holes=holes,absent=absent,params=params,options=options)
            if mode=="auto":
                del g["views"][0]["length"]
            if mode in ("wrong-event","wrong-array","wrong-size","foreign"):
                rejected(exe,root,g)
                continue
            r,out=storage_job(exe,root,g,["--window",311,"--driver","lucene","--allow-partial"])
            s=r["summary"]
            coverage=r["coverage"]
            assert coverage["direct"]+coverage["missing"]==len(buf)
            assert r["assemblies"][0]["level"]==1
            if mode in ("disagree","overrule","double"):
                n=59 if mode=="double" else 3
                assert coverage["missing"]==n and s["written"]==len(body)-n,(mode,s,coverage)
                assert s["status"]=="partial"
                for rec,data in zip(r["receipts"],out):
                    off=rec["logical"]["offset"]
                    assert body[off:off+len(data)]==data
                if mode!="double":
                    assert coverage["conflict"]==3
                    for e in coverage["evidence"]:
                        assert e["derivation"]["method"]=="mirror-conflict"
                        assert len(e["derivation"]["inputs"])==len(blocks)
                    assert [(e["offset"],e["length"]) for e in coverage["evidence"]]==[(957,2),(3017,1)]
            else:
                assert out==[body] and s["status"]=="completed"
                if mode=="fallback":
                    assert coverage["fallback"]==182
                    assert [x["source_id"] for x in coverage["evidence"]]==["leaf1","leaf0"]
                if mode in ("missing","stale"):
                    assert coverage["fallback"]==len(buf)
                    assert r["candidates"][0]["content"][0]["source_id"]==("leaf1" if mode=="missing" else "leaf0")
    print("MD RAID1 agreement, fallback, disagreement, missing, stale and pinning cases passed",flush=True)


def stripes(exe):
    for mode in ("regular","absent","unknown-size","uneven1","uneven2","unknown-layout","hole"):
        with tempfile.TemporaryDirectory() as tmp:
            root=Path(tmp)
            unit=1024
            body=record()
            unequal=mode in ("uneven1","uneven2","unknown-layout")
            original=mode=="uneven1"
            if unequal:
                # Independent hand-enumerated ordering for capacities 5,7,8.
                order=[0,1,2]*5
                order+=([2,1,2,1] if original else [1,2,1,2])+[2]
                at=15*unit-151
            else:
                order=[0,1,2]*8
                at=unit+83
            stream=(b"_"*at+body).ljust(len(order)*unit,b"Z")
            blocks=[bytearray() for _ in range(3)]
            starts=[]
            for index,slot in enumerate(order):
                starts.append(len(blocks[slot]))
                blocks[slot]+=stream[index*unit:(index+1)*unit]
            options={}
            holes={}
            if mode=="hole":
                holes[0]=[(1041,213)]
            if mode=="absent":
                options["member_bytes"]=[len(x) for x in blocks]
            g=graph(root,blocks,len(stream),component=min(map(len,blocks)),
                    flags=4096 if mode in ("uneven1","uneven2") else 0,
                    absent=[0] if mode in ("absent","unknown-size") else [],
                    options=options,layout=1 if original else 2 if unequal else 0,
                    holes=holes)
            if mode in ("regular","absent","uneven1"):
                del g["views"][0]["length"]
            if mode in ("unknown-size","unknown-layout"):
                rejected(exe,root,g)
                continue
            flags=["--driver","lucene","--window",331,"--allow-partial",
                   "--read",f"{at-139}:{len(body)+190}"]
            r,out=storage_job(exe,root,g,flags)
            assert len(r["candidates"])==1
            s=r["summary"]
            c=r["candidates"][0]
            z=r["assemblies"][0]["zones"]
            assert len(z)==(3 if unequal else 1)
            if unequal:
                assert z[1]["shift"]==int(original)
                assert z[1]["slots"]==[1,2]
            if mode in ("absent","hole"):
                expected=(3072,1024) if mode=="absent" else (3089,213)
                # The read grant starts in a missing stripe 56 bytes before
                # its end. This gap is outside the carved file.
                expected_gaps=[dict(offset=expected[0],length=expected[1])]
                if mode=="absent":
                    expected_gaps.insert(0,dict(offset=at-139,length=unit-(at-139)))
                assert s["gaps"]==expected_gaps
                assert r["coverage"]["missing"]==sum(g["length"] for g in expected_gaps)
                assert s["status"]=="partial" and s["written"]==len(body)-expected[1]
                for rec,data in zip(r["receipts"],out):
                    atfile=rec["logical"]["offset"]
                    assert data==body[atfile:atfile+len(data)]
            else:
                assert out==[body] and s["status"]=="completed"
            for part in c["content"]:
                if part["state"]=="missing":
                    continue
                for delta in range(part["length"]):
                    index,inside=divmod(at+part["offset"]+delta,unit)
                    assert part["source_id"]=="leaf"+str(order[index])
                    assert part["physical"]+delta==START+starts[index]+inside
    print("MD RAID0 equal, both multi-zone orders, unaligned, missing, sparse loss and rejected ambiguity passed",flush=True)


def partition_chain(exe):
    original, payload = gpt_ext4_disk()
    chunks = [b"".join(original[i:i+4096] for i in range(k*4096, len(original), 8192))
              for k in range(2)]
    at = original.index(payload)
    for args in (["--layout", "--max-read", 2*75264],
                 ["--driver", "ext4", "--driver", "lucene", "--partition", 1]):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            g = graph(root, chunks, 0, unit=4096, span=len(chunks[0])+2*START)
            del g["views"][0]["length"]
            report, bodies = storage_job(exe, root, g, args)
            s = report["summary"]
            assert report["assemblies"][0]["length"] == len(original)
            if "--layout" in args:
                assert not bodies and s["read_bytes"] == 75264
                continue
            assert bodies == [payload] and s["coalesced_deliveries"] == 1, s
            assert report["coverage"]["offset"] == 1<<20
            assert report["coverage"]["length"] == 32<<20
            for result in report["candidates"]:
                assert len(result["content"]) == 2
                for part in result["content"]:
                    unit, inside = divmod(at + part["offset"], 4096)
                    assert part["source_id"] == "leaf"+str(unit%2)
                    assert part["physical"] == START + unit//2*4096 + inside
    print("MD RAID0 -> GPT -> ext4 and Lucene matched original from 2 physical members", flush=True)


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or os.geteuid()==0:
        raise SystemExit("Requires isolated non-root remote lab")
    exe=Path(sys.argv[1]).resolve()
    mirror(exe)
    stripes(exe)
    partition_chain(exe)
