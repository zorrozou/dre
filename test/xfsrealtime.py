"""XFS classic realtime, metadata, independent allocation and fault controls."""
import copy
import hashlib
from pathlib import Path
import struct
import sys
import tempfile

from allocation import checked
from extmeta import crc
from xfsdevices import (MIB, SIZE, create, listing, originals, require_lab, spec, stacked,
                        trial, validate, write_at)


def field(b, offset, length):
    return int.from_bytes(b[offset:offset+length],"big")


def metadata(root):
    # Independent decoder for two single-run system files in this fixture.
    with (root/"image").open("rb") as src:
        sb = src.read(512)
        assert field(sb,4,4)==4096 and field(sb,104,2)==512
        def load(at):
            no = field(sb,at,8)
            group,low = divmod(no,1<<(sb[123]+sb[124]))
            offset = group*field(sb,84,4)*4096+low*512
            src.seek(offset)
            core = src.read(512)
            assert field(core,152,8)==no and core[5]==2
            rec = field(core,184,8)
            assert 4096*(rec&0x1fffff)==field(core,56,8)
            fsb = (rec>>21) | ((field(core,176,8)&511)<<43)
            group,low = divmod(fsb,1<<sb[124])
            return (group*field(sb,84,4)+low)*4096
        return sb,load(64),load(72)


def inspect(exe,root,doc,member,first,n):
    r,b = trial(exe,root,doc,"--inspect-allocation",f"{first}:{n}",
                "--allocation-history","--allocation-member",member)
    assert not b
    return checked(r,"xfs",first,n,member=member)


def missing(exe,root):
    def confirm(doc,reason):
        r = listing(exe,root,doc)
        assert len(r["candidates"])==40 and reason in str(r["filesystems"]),r["filesystems"]
        for c in r["candidates"]:
            assert c["file"].get("links") and c["readable"]==0
            assert all(x["state"]=="missing" and "member" not in x for x in c["file"]["runs"])
    confirm(spec(root,None),"unavailable")
    confirm(spec(root,None,rt="rt",missing_rt=True),"unavailable")
    with (root/"wrong").open("xb") as f:
        f.truncate(SIZE-4096)
    confirm(spec(root,None,rt="wrong"),"size mismatch")
    with (root/"wrong").open("r+b") as f:
        f.truncate(SIZE+4096)
    confirm(spec(root,None,rt="wrong"),"size mismatch")
    doc = spec(root,None,rt="rt")
    doc["members"].append(dict(id="two",missing_bytes=SIZE))
    doc["attachments"].append(dict(id="swap",role="xfs-rt",view="two"))
    listing(exe,root,doc,invalid=True)
    doc["attachments"].pop()
    doc["members"].pop()
    doc["attachments"][0]["role"]="not-realtime"
    listing(exe,root,doc,invalid=True)
    r,b = trial(exe,root,spec(root,None),"--allow-partial")
    assert not b and r["summary"]["delivered"]==0
    print("XF06 realtime absent, explicit missing, short, long, duplicate role, invalid role and no fallback passed",flush=True)


def broken(exe,root):
    sb,bm,sm = metadata(root)
    image = root/"image"
    doc = spec(root,None,rt="rt")
    for pos in (bm,sm):
        with image.open("rb") as f:
            f.seek(pos)
            orig = f.read(1)
        write_at(image,pos,bytes([orig[0]^1]))
        try:
            r = listing(exe,root,doc)
            assert "disagree" in str(r["filesystems"]),r["filesystems"]
            assert len(r["candidates"])==40 and all(c["readable"]==0 for c in r["candidates"])
        finally:
            write_at(image,pos,orig)
    for at in (16,24,64,72,80,92,125,152):
        b = bytearray(sb)
        if at in (64,72):
            b[at:at+8] = b[56:64]
        else:
            b[at] ^= 128
        b[224:228] = bytes(4)
        struct.pack_into("<I",b,224,crc(b)^0xffffffff)
        write_at(image,0,b)
        try:
            r = listing(exe,root,doc)
            assert not r.get("candidates") and "realtime geometry" in str(r["filesystems"]),r["filesystems"]
        finally:
            write_at(image,0,sb)
    doc["members"][0]["gaps"] = [dict(offset=bm+31,length=1)]
    r = listing(exe,root,doc)
    assert len(r["candidates"])==40 and all(c["readable"]==0 for c in r["candidates"])
    a = inspect(exe,root,doc,"fast",0,4096)
    assert a["unknown_bytes"]==4096 and a["free_bytes"]==0
    assert any(x["kind"]=="claim" for x in a["evidence"])
    print("XF06 realtime bitmap, summary, 8 checksummed geometry faults and 1 missing byte, independent historical claim retained",flush=True)


def isolation(exe,root,c):
    expected = originals("rt")
    file = c["file"]
    body = expected[file["links"][0]["path"]]
    run, = file["runs"]
    start = run.get("physical",0)
    obj = file["key"]["object"]
    assert start==0
    doc = spec(root,None,rt="rt")
    a = inspect(exe,root,doc,"fast",start,4096)
    assert a["free_bytes"]==4096 and a["history"]
    assert any(x["kind"]=="claim" and x["owner"].startswith(obj+"/") for x in a["evidence"])
    assert any(x["kind"]=="history_unknown" for x in a["evidence"])
    other = inspect(exe,root,doc,"data",start,4096)
    assert other["occupied_bytes"]==4096 and not any(x.get("owner","").startswith(obj+"/")
                                                       for x in other["evidence"])
    faulty = copy.deepcopy(doc)
    faulty["members"][-1]["gaps"] = [dict(offset=start+184,length=73)]
    r,b = trial(exe,root,faulty,"--allow-partial")
    assert len(b)==41 and sorted(b)==sorted([body[:184],body[257:]]+[v for v in expected.values() if v!=body])
    affected, = [v for v in r["candidates"] if v["grade"]=="partial"]
    assert affected["readable"]==len(body)-73 and affected["file"]["key"]["object"]==obj
    assert [x["logical"]["offset"] for x in r["receipts"] if x["candidate_id"]==affected["id"]]==[0,257]
    print("XF06 realtime at byte 0 free, primary occupied at 0, 73 missing bytes isolated to one object",flush=True)
    # No identifier is stored in a classic RT data member. Use a known
    # original digest to distinguish a same-sized, unrelated source.
    with (root/"blank").open("xb") as f:
        f.truncate(SIZE)
    wrong = spec(root,None,rt="blank")
    r,b = trial(exe,root,wrong,"--match-sha256",hashlib.sha256(body).hexdigest())
    assert not b and not r["summary"]["delivered"]
    r = listing(exe,root,wrong)
    assert len(r["candidates"])==40 and all(any(x["check"]=="XFS realtime" and
          x["result"]=="supplied" and "no independent device UUID" in x["reason"]
          for x in row["evidence"]) for row in r["candidates"])
    print("XF06 same-sized empty member explicitly unverified, known digest blocked delivery",flush=True)
    # Verify a caller-provided logical image hash before XFS sees a
    # same-sized but unrelated member. No per-file hashes are needed.
    import json
    from acceptance import cli
    from storage import source_hash
    wanted = "fast="+source_hash(root/"rt")
    with tempfile.TemporaryDirectory(dir=root) as tmp:
        work = Path(tmp)
        plan = root/"member-plan"
        plan.write_text(json.dumps(wrong))
        p = cli(exe,"plan","--storage",plan,"--driver","xfs","--list-only",
                "--work",work,"--member-sha256",wanted)
        plan.write_text(json.dumps(p))
        cli(exe,"run","--plan",plan,"--approve",p["id"],fail=True)
        state = work/("job-"+p["id"])
        assert not (state/"state.json").exists()
        assert all(path.name=="job.lock" for path in state.iterdir())
    known = listing(exe,root,doc,"--member-sha256",wanted)
    assert len(known["candidates"])==40 and known["verified_members"]==[
        dict(id="fast",bytes=SIZE,sha256=wanted.split("=")[1])]
    assert not known["attachments"][0].get("metadata_only")
    print("FS04 equal-size unrelated RT source rejected, all 40 real mappings passed with one member digest",flush=True)


def mixed(exe,root):
    create(root,"mixed")
    sb,bm,sm = metadata(root)
    assert field(sb,80,4)==4
    doc = spec(root,None,rt="rt")
    files = {"plain-keep":hashlib.shake_256(b"main").digest(9137),
             "rt/live":hashlib.shake_256(b"live").digest(115387),
             "rt/remove":hashlib.shake_256(b"remove").digest(71047),
             "rt/sparse":b"first"+bytes(256*1024-5)+b"last"}
    r,b = trial(exe,root,doc,"--include-live")
    assert len(r["candidates"])==4 and sorted(b)==sorted(files.values()),r["filesystems"]
    rows = {c["file"]["links"][0]["path"]:c["file"] for c in r["candidates"]}
    assert rows.keys()==files.keys()
    assert rows["rt/remove"]["status"]=="deleted"
    assert [run["state"] for run in rows["rt/sparse"]["runs"]]==["data","known_zero","known_zero","data"]
    assert rows["plain-keep"]["runs"][0]["member"]=="data"
    assert rows["rt/live"]["runs"][0]["member"]=="fast"
    a = inspect(exe,root,doc,"fast",0,SIZE)
    assert a["occupied_bytes"]==163840 and a["free_bytes"]==SIZE-163840
    assert a["occupied_bytes"]==(field(sb,24,8)-field(sb,152,8))*16384
    image = root/"image"
    with image.open("rb") as src:
        blocks = []
        for off,n in [(bm,8192),(sm,4096)]:
            src.seek(off)
            blocks.append((off,src.read(n)))
    try:
        for off,original in blocks:
            # Word endianness is a property of the origin, not the host.
            swapped = b"".join(original[i:i+4][::-1] for i in range(0,len(original),4))
            write_at(image,off,swapped)
        rev = listing(exe,root,doc,"--include-live")
        assert len(rev["candidates"])==4 and "big endian" in str(rev["candidates"])
        before = copy.deepcopy(rows)
        for file in before.values():
            for proof in file["evidence"]:
                if proof["check"]=="XFS realtime":
                    assert "little endian" in proof["reason"]
                    proof["reason"] = proof["reason"].replace("little endian","big endian")
        assert before=={c["file"]["links"][0]["path"]:c["file"] for c in rev["candidates"]}
    finally:
        for off,original in blocks:
            write_at(image,off,original)
    r,b = trial(exe,root,spec(root,None),"--include-live")
    assert b==[files["plain-keep"]] and r["summary"]["status"]=="partial"
    assert not listing(exe,root,spec(root,None),"--method","residue").get("candidates")
    print("XF06 mixed 16 KiB RT unit, 4 files 457719 bytes, 163840 allocated, both word orders and independent main file passed",flush=True)


def main(exe,mode):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        if mode=="mixed":
            mixed(exe,root)
            return
        create(root,mode)
        doc = spec(root,"log" if mode=="both" else None,rt="rt")
        r,b = trial(exe,root,doc)
        validate(r,b,mode)
        assert all(z.get("source_id")=="realtime" for c in r["candidates"] for z in c["content"])
        if mode=="both":
            assert not listing(exe,root,spec(root,None,rt="rt")).get("candidates")
            assert not listing(exe,root,spec(root,None),"--method","residue").get("candidates")
            stacked(exe,root,mode)
        else:
            missing(exe,root)
            broken(exe,root)
            zero, = [c for c in r["candidates"] if c["file"]["runs"][0].get("physical",0)==0]
            isolation(exe,root,zero)


if __name__=="__main__":
    require_lab()
    for mode in sys.argv[2:] or ("rt","both","mixed"):
        assert mode in ("rt","both","mixed")
        main(Path(sys.argv[1]).resolve(),mode)
