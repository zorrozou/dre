"""XF05b. Recover witnessed releases after shrinking a still-linked file."""
import argparse
from hashlib import shake_256, sha256
from pathlib import Path
import re
from tempfile import TemporaryDirectory

from baseline import run_one
from xfscases import FROZEN
from xfsdatareleased import xfs_info
from restart import Job
from xfsdevices import create, listing, require_lab, spec, trial
from xfsrefcount import read_at
from xfsreleased import numbers, restart
from xfssearch import alternate, log_extent

MODE = ("--method", "before-truncate")
PART = (*MODE, "--allow-partial")
JOIN = (*PART, "--join-fragments")
CUTS = (0, 4096, 8705, 32768, 69632, 71047)
SIZE = 71047


def originals(root, mode):
    # Require agreement between the original bytes, kernel FIEMAP
    # recorded before truncation, and the unmounted volume. A newly
    # released block can contain another writer's data, checked separately.
    later = []
    image = root / "image"
    if mode == "xcutreuse":
        copy = shake_256(b"later").digest(4 << 20)
        for line in (root/"later").read_text().splitlines():
            tag, *fields = line.split()
            log, pos, length, flags = map(int, fields)
            assert tag == "DRE_LATER" and length > 0 and flags in (0,1)
            assert read_at(image, pos, length) == copy[log:log+length]
            later.append((pos, pos+length))
        assert sum(b-a for a,b in later) == len(copy)
    free = xfs_info(image, "freesp -d")
    ag = [(int(off)*4096, (int(off)+int(n))*4096)
          for off,n in re.findall(r"^\s*0\s+(\d+)\s+(\d+)\s*$", free, re.M)]
    out, lost, controls, seen, blocks = {}, set(), set(), set(), set()
    for row in (root/"positions").read_text().splitlines():
        tag, *fields = row.split()
        i,n,count,*values = map(int, fields)
        assert tag == "DRE_RANGE" and i not in seen and n not in out
        assert 1 <= count <= 4 and len(values) == 4*count
        seen.add(i)
        size = CUTS[i%6] if mode=="xcutmix" else 0
        skip = ((size+4095)//4096)*4096
        body = shake_256(f"data-{i}".encode()).digest(SIZE)
        if size==SIZE:
            controls.add(n)
        # In this fixture all positions are in AG 0. Confirm the slot
        # directly, without referring to candidates from the scanner.
        slot = read_at(image,n*512,512)
        assert slot[:2]==b"IN" and int.from_bytes(slot[152:160],"big")==n
        assert int.from_bytes(slot[56:64],"big")==size
        assert int.from_bytes(slot[16:20],"big")==1
        cursor, parts = 0, []
        for j in range(count):
            off, pos, length, flags = values[j*4:j*4+4]
            assert off==cursor and length>0 and pos%4096==length%4096==0
            assert flags == int(j==count-1)
            used=set(range(pos,pos+length,4096))
            assert not blocks & used
            blocks.update(used)
            cursor += length
            live = max(0,min(off+length,size)-off)
            if live:
                assert read_at(image,pos,live)==body[off:off+live]
            start,end = max(skip,off),min(cursor,SIZE)
            if start>=end:
                continue
            first = pos+start-off
            assert any(a<=first and pos+length<=b for a,b in ag)
            piece = read_at(image,first,end-start)
            if any(a<pos+length and first<b for a,b in later):
                assert piece != body[start:end]
                lost.add(n)
            else:
                assert piece == body[start:end]
            parts.append((start,first,end-start))
        assert cursor==18*4096 and bool(parts)==(size<SIZE)
        out[n]=(size,skip,parts,body)
    assert seen==set(range(240)) and len(out)==240
    assert bool(lost)==bool(later)
    assert len(controls)==(40 if mode=="xcutmix" else 0)
    return out,set(out)-lost-controls,lost,controls


def exact(report, bodies, truth, expected, *, merged=True):
    assert numbers(report)==expected, (len(expected),len(numbers(report)),
            sorted(expected-numbers(report))[:8],sorted(numbers(report)-expected)[:8])
    items, todo, contents = {}, {}, {}
    for c in report["candidates"]:
        obj=c["file"]
        key=obj["key"]
        n=int(key["object"])
        size,start,rows,body=truth[n]
        assert n not in items.values() and c["id"] not in items
        items[c["id"]]=n
        assert obj["status"]=="historical" and obj["require_partial"] and not obj.get("links")
        assert key["generation"] and key["snapshot"].startswith("before-truncate-")
        assert obj["size"]==SIZE and c["readable"]==SIZE-start
        assert c["grade"]=="partial" and c["disposition"]=="fragments"
        evidence={v["check"]:v["result"] for v in c["evidence"]}
        assert evidence["XFS before truncate"]==evidence["XFS released suffix"]=="corroborated"
        assert evidence["historical ownership"]==evidence["mapping"]=="unknown"
        assert all(span["source_id"]=="main" for span in c["content"] if span["state"]=="data")
        for spans in (obj["runs"],c["content"]):
            if start:
                first=spans[0]
                assert first["state"]=="missing" and first["offset"]==0 and first["length"]==start
                assert not first.get("physical") and not first.get("source_id")
                spans=spans[1:]
            assert len(spans)==len(rows)
            for data, (off,pos,length) in zip(spans,rows,strict=True):
                assert data["state"]=="data" and data["offset"]==off
                assert data["physical"]==pos and data["length"]==length
        contents[c["id"]]=body[start:]
        if merged:
            todo[n,start]=body[start:]
        else:
            for off,_,length in rows:
                todo[n,off]=body[off:off+length]
    for rec,b in zip(report["receipts"],bodies,strict=True):
        n=items[rec["candidate_id"]]
        assert todo.pop((n,rec["logical"]["offset"]))==b
        assert rec["logical"]["length"]==len(b) and rec["file"].endswith(".part")
        assert rec["verified"] and rec["sha256"]==sha256(b).hexdigest()
    assert not todo
    return contents


def compare(root, tools, mode, truth, expected):
    targets = {}
    for n in expected:
        _,start,_,body=truth[n]
        targets[f"tail-{n}"]=body[start:]
        if start:
            targets[f"whole-{n}"]=body
    for name,args in (("xfsrecover",("-q","-o","$OUT")),("xfsrecover-go",("-out","$OUT"))):
        exe=tools/name
        assert sha256(exe.read_bytes()).hexdigest()==FROZEN[name]
        result=run_one(root/"image",name,[exe,*args,"$INPUT"],targets,
                       lambda path:path.startswith(("files/","partial/","raw/")))
        assert result["exit"]==0
        hits=set(result["confirmed"])
        tails={int(key[5:]) for key in hits if key.startswith("tail-")}
        whole={int(key[6:]) for key in hits if key.startswith("whole-")}
        # A newly observed complete old version with a retained prefix
        # must be reviewed separately before claiming parity.
        assert tails<=expected and not whole
        print("XF05b legacy",mode,name,len(tails),len(whole),flush=True)


def controls_and_restart(exe,root,doc,truth,wanted,report,by_id):
    c=report["candidates"][-1]
    value=by_id[c["id"]]
    for args in (MODE, (*JOIN,"--directory","d"), (*PART,"--match-sha256",sha256(value).hexdigest())):
        withheld,data=trial(exe,root,doc,*args)
        assert not data and not withheld["summary"]["written"]
    for other in ("before-truncate","standard","current","journal","no-log","physical-inodes",
                  "physical-search","user-xattr","link-target","released","residue","residue-trim",
                  "surviving-groups","truncated","backup","v4"):
        listing(exe,root,doc,*MODE,"--method",other,invalid=True)
    print("XF05b controls",3,16,flush=True)
    restart(exe,root,doc,report,by_id,"main",options=PART,tag="XF05b",
            verify_all=lambda r,b: exact(r,b,truth,wanted))
    job=Job(exe,None,root/"budget",doc,("--driver","xfs",*MODE))
    plan=job.plan("--list-only","--max-read",str(16<<20))
    job.call("run",plan,fail=True)
    r=job.report(plan)
    assert r["summary"]["read_bytes"]<=16<<20
    assert not r.get("candidates") and not r.get("receipts") and not list(job.out.iterdir())
    print("XF05b budget",16<<20,r["summary"]["read_bytes"],flush=True)


def metadata(exe,root,doc,wanted):
    image=root/"image"
    n=min(wanted)
    def check(config,expected):
        r=listing(exe,root,config,*MODE)
        assert numbers(r)==expected,(len(numbers(r)),len(expected))
    large=int.from_bytes(read_at(image,n*512+120,8),"big")&0x10
    data_count,attr_count=(31,79) if large else (79,81)
    for offset in (5,19,63,71,data_count,attr_count,95,119,151,159):
        def change(row):
            row[offset]^=1
        with alternate(image,n,change):
            check(doc,wanted-{n})
    missing=spec(root,None)
    missing["members"][0]["gaps"]=[dict(offset=n*512+100,length=1)]
    check(missing,wanted-{n})
    log=log_extent(image)
    for part in (log,dict(offset=log["offset"]+521,length=1)):
        denied=spec(root,None)
        denied["members"][0]["gaps"]=[part]
        check(denied,set())
    check(doc,wanted)
    print("XF05b metadata",10,1,2,len(wanted)-1,len(wanted),flush=True)


def retained(exe,root,doc,truth,wanted):
    # Separately authorize the present-day contents. They never extend a
    # historical run, even if the same operation includes a live grant.
    selection={n:t for n,t in truth.items() if t[0]>0}
    live,files=trial(exe,root,doc,"--method","current","--include-live")
    keys={c["id"]:int(c["file"]["key"]["object"]) for c in live["candidates"]}
    found={}
    for rec,b in zip(live["receipts"],files,strict=True):
        n=keys[rec["candidate_id"]]
        if n in truth:
            assert b==truth[n][3][:truth[n][0]]
            if b:
                found[n]=b
    assert set(found)==set(selection)
    r,b=trial(exe,root,doc,*JOIN,"--include-live")
    exact(r,b,truth,wanted)
    print("XF05b current",len(found),sum(map(len,found.values())),len(b),flush=True)


def gaps(exe,root,truth,wanted):
    count=0
    for layout in (2,3,4):
        # Include boundaries after the start of the recovered tail.
        target=next(n for n in sorted(wanted) if len(truth[n][2])==layout)
        _,start,rows,body=truth[target]
        pivot=rows[1][0]
        for lo,hi in ((start,start+1),(pivot-1,pivot+1),(SIZE-1,SIZE),(start+1,SIZE-1)):
            copy=spec(root,None)
            lost=[]
            for off,pos,length in rows:
                a,b=max(off,lo),min(off+length,hi)
                if a<b:
                    lost.append(dict(offset=pos+a-off,length=b-a))
            assert sum(r["length"] for r in lost)==hi-lo
            copy["members"][0]["gaps"]=sorted(lost,key=lambda r:r["offset"])
            r,got=trial(exe,root,copy,*JOIN,"--object",str(target))
            want=[(off,b) for off,b in ((start,body[start:lo]),(hi,body[hi:])) if b]
            assert got==[b for _,b in want],(layout,lo,hi,list(map(len,got)))
            c,=r["candidates"]
            assert c["readable"]==SIZE-start-(hi-lo) and c["grade"]=="partial"
            for rec,(offset,content) in zip(r["receipts"],want,strict=True):
                assert rec["logical"]==dict(offset=offset,length=len(content))
                assert rec["verified"] and rec["sha256"]==sha256(content).hexdigest()
            count+=1
    print("XF05b gaps",count,flush=True)


def check(exe,root,mode,tools,prior):
    create(root,mode)
    truth,eligible,lost,controls=originals(root,mode)
    doc=spec(root,None)
    if prior:
        listing(prior,root,doc,*MODE,invalid=True)
        old,b=trial(prior,root,doc,"--method","standard","--allow-partial","--join-fragments")
        assert not numbers(old)&eligible
        if mode=="xcutreuse":
            assert b in ([],[shake_256(b"later").digest(4<<20)])
        else:
            assert not b
        print("XF05b prior",mode,len(b),flush=True)
    report,body=trial(exe,root,doc,*JOIN)
    by_id=exact(report,body,truth,eligible)
    print("XF05b suffix",mode,len(body),sum(map(len,body)),len(lost),len(controls),flush=True)
    if tools:
        compare(root,tools,mode,truth,eligible)
    if mode=="xcut":
        controls_and_restart(exe,root,doc,truth,eligible,report,by_id)
        metadata(exe,root,doc,eligible)
    elif mode=="xcutmix":
        retained(exe,root,doc,truth,eligible)
        gaps(exe,root,truth,eligible)
        parts,b=trial(exe,root,doc,*PART)
        exact(parts,b,truth,eligible,merged=False)
        print("XF05b segments",len(b),sum(map(len,b)),flush=True)


if __name__=="__main__":
    require_lab()
    parser=argparse.ArgumentParser()
    parser.add_argument("exe",type=Path)
    parser.add_argument("--tools",type=Path)
    parser.add_argument("--previous",type=Path)
    args=parser.parse_args()
    for mode in ("xcut","xcutmix","xcutreuse"):
        with TemporaryDirectory() as t:
            check(args.exe.resolve(strict=True),Path(t),mode,args.tools,args.previous)
