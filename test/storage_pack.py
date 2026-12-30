"""IT04b. Freeze small synthetic storage layouts with independent byte answers."""
from hashlib import file_digest
from itertools import combinations,permutations
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory
from zipfile import ZIP_DEFLATED,ZipFile,ZipInfo

from acceptance import record
from mdread import graph
from mdten import UNIT,compare,encode as encode_ten
from parity import encode,payload,positions
from storage import source_hash,storage_job

K = 1024
SPAN = 2<<20
WINDOW = 311


def clipped(losses,start,length):
    return [(max(lo,start)-start,min(hi,start+length)-start) for lo,hi in losses
            if lo<start+length and hi>start]


def stripes(root,mode):
    # The first 15 units use all three devices. The remaining five units
    # use the surviving capacity and differ between the two layout versions.
    unit = K
    body = record()
    uneven = mode in ("original","alternate")
    order = [0,1,2]*8
    pos = unit+83
    if uneven:
        order = [0,1,2]*5+([2,1,2,1] if mode=="original" else [1,2,1,2])+[2]
        pos = 15*unit-151
    ref = (b"!"*pos+body).ljust(len(order)*unit,b"&")
    disks = [bytearray() for _ in range(3)]
    missing = [0] if mode=="absent" else []
    losses = []
    for i,slot in enumerate(order):
        disks[slot].extend(ref[i*unit:(i+1)*unit])
        if slot in missing:
            losses.append((i*unit,(i+1)*unit))
    options = dict(member_bytes=list(map(len,disks))) if missing else None
    g = graph(root,disks,len(ref),component=min(map(len,disks)),span=SPAN,
              layout=1 if mode=="original" else 2 if uneven else 0,
              flags=4096 if uneven else 0,options=options,absent=missing)
    return dict(spec=g,ref=ref,body=body,pos=pos,losses=losses,read=(pos-139,len(body)+190))


def mirror(root,mode):
    body = record()
    ref = (b"prefix"+body).ljust(8192,b"|")
    alt = bytearray(ref)
    holes,losses,params = {},[],{}
    if mode=="fallback":
        holes = {0:[(307,99)],1:[(1031,83)]}
    else:
        for at in (957,958,3017):
            alt[at] ^= 1
        if mode=="stale":
            params[1] = dict(events=33)
        else:
            losses = [(957,959),(3017,3018)]
    g = graph(root,[ref,alt],len(ref),level=1,unit=0,layout=0,span=SPAN,
              holes=holes,params=params)
    return dict(spec=g,ref=ref,body=body,pos=6,losses=losses)


def parity(root,level,absent,perm=None,third=False):
    n = 3 if level==5 else 5
    unit = 4096
    ref,body = payload(n,unit,level,rows=3)
    disks = encode(ref,level,2,n,unit)
    holes = {4:[(512,257)]} if third else {}
    losses = [(slot*unit+512,slot*unit+769) for slot in (1,2)] if third else []
    g = graph(root,disks,len(ref),level=level,layout=2,unit=unit,span=SPAN,
              absent=absent,holes=holes)
    if perm is not None:
        g["views"][0]["inputs"] = ["leaf"+str(i) for i in perm]
        for index,member in enumerate(g["members"]):
            old = Path(member["path"])
            new = old.with_name("renamed-"+str(perm[index]))
            old.rename(new)
            member["path"] = str(new)
    rebuilt = 0
    for row in range(3):
        order,_,_ = positions(level,2,n,row)
        rebuilt += unit*len(set(order).intersection(absent))
    return dict(spec=g,ref=ref,body=body,pos=unit-2,losses=losses,
                rebuilt=rebuilt-sum(b-a for a,b in losses))


def damaged(root,dirty):
    # A, B, parity. Start halfway through A and remove the final 16 KiB of P.
    unit = 64*K
    ref = bytearray((i*7+(i>>4))%251 for i in range(unit*2))
    pos = 32*K
    ref[pos:pos+6] = b"DRE096"
    body = bytes(ref[pos:])
    g = graph(root,encode(ref,5,2,3,unit),len(ref),level=5,layout=2,unit=unit,span=SPAN,
              absent=[1],clean=not dirty,holes={2:[(48*K,16*K)]})
    return dict(spec=g,ref=bytes(ref),body=body,pos=pos,losses=[((64 if dirty else 112)*K,128*K)],
                rebuilt=0 if dirty else 48*K,read=(32*K,96*K),fixed=True)


def ten(root,near,far,offset,pair):
    blocks,owners,ref,body,pos = encode_ten(4,near,far,offset,[4])
    layout = near | (far<<8) | (int(offset)<<16)
    g = graph(root,blocks,len(ref),level=10,layout=layout,unit=UNIT,absent=pair,span=SPAN)
    losses = [(i*UNIT,(i+1)*UNIT) for i,slots in enumerate(owners) if slots.issubset(pair)]
    return dict(spec=g,ref=ref,body=body,pos=pos,losses=losses)


def cases():
    for perm in permutations(range(3)):
        yield "s02-"+"".join(map(str,perm)),parity,(5,(),perm)
    yield "s04-stale",mirror,("stale",)
    for name,mode in (("s07-unaligned","regular"),("s08-loss","absent"),
                      ("s09-v1","original"),("s09-v2","alternate")):
        yield name,stripes,(mode,)
    yield "s10-fallback",mirror,("fallback",)
    yield "s11-conflict",mirror,("conflict",)
    for i in range(3):
        yield "s12-"+str(i),parity,(5,(i,))
    yield "s13-hole",damaged,(False,)
    yield "s14-dirty",damaged,(True,)
    for a,b in combinations(range(5),2):
        yield f"s15-{a}{b}",parity,(6,(a,b))
    yield "s16-third",parity,(6,(2,3),None,True)
    for mode,n,f,o in (("near",2,1,False),("far",1,2,False),("offset",1,2,True)):
        for pair in [(0,1),(0,2)]:
            yield f"s17-{mode}-{pair[0]}{pair[1]}",ten,(n,f,o,pair)


def add(z,name,body):
    # Do not include a host timestamp, UID, or path in the transport.
    info = ZipInfo(name,(2026,1,1,0,0,0))
    info.create_system = 3
    info.external_attr = 0o100400<<16
    z.writestr(info,body,compress_type=ZIP_DEFLATED,compresslevel=1)


def freeze(exe,z,key,suite,make,args):
    with TemporaryDirectory() as name:
        root = Path(name)
        item = make(root,*args)
        spec,ref = item["spec"],item["ref"]
        start,length = item.get("read",(0,len(ref)))
        losses = item["losses"]
        clipped_losses = clipped(losses,start,length)
        opts = ["--driver","lucene","--allow-partial","--read",f"{start}:{length}","--window",WINDOW]
        if item.get("fixed"):
            rule = root/"rule.json"
            rule.write_text(json.dumps(dict(name="span",header_hex=b"DRE096".hex(),fixed_bytes=96*K)))
            opts[:2] = ["--rule",rule]
        report,outputs = storage_job(exe,root,spec,opts,replay=False)
        compare(root,report,ref[start:start+length],clipped_losses,
                rebuilt=item.get("rebuilt",0),read_offset=start)
        pos,body = item["pos"],item["body"]
        hits = clipped(losses,pos,len(body))
        if not hits:
            assert outputs==[body],key
        else:
            assert outputs!=[body],key
            covered = bytearray(len(body))
            for row,data in zip(report.get("receipts") or [],outputs,strict=True):
                offset = row["logical"]["offset"]
                assert data==body[offset:offset+len(data)]
                assert not clipped(hits,offset,len(data))
                assert not any(covered[offset:offset+len(data)])
                covered[offset:offset+len(data)] = bytes([1])*len(data)
            if key.startswith("s17-"):
                # The primary signature is on an unavailable copy.
                assert not outputs and hits[0][0]==0
            else:
                assert sum(covered)==len(body)-sum(b-a for a,b in hits)
        if item.get("fixed"):
            expected = 32*K+item["rebuilt"]
            assert b"".join(outputs)==body[:expected]
            assert all(c["grade"]=="partial" for c in report["candidates"])
        s = report["summary"]
        assert s["status"]==("partial" if clipped_losses else "completed")
        assert len(report["assemblies"])==1
        coverage = report["coverage"]
        assert coverage["conflict"]==(3 if key=="s11-conflict" else 0)
        if key=="s10-fallback":
            assert coverage["fallback"]==182
        plan = json.loads((root/"plan.json").read_text())
        file = root/"work"/("job-"+plan["id"])/"state.json"
        pin = json.loads(file.read_text())["body"]["source_digest"]
        members = []
        for i,member in enumerate(spec["members"]):
            source = Path(member["path"])
            members.append(dict(id=member["id"],size=source.stat().st_size,sha256=source_hash(source),
                                gaps=member.get("gaps",[])))
            add(z,key+"/"+str(i),source.read_bytes())
        answer = dict(algorithm=plan["algorithm"],status=s["status"],written=s["written"],
                      candidates=report.get("candidates") or [],receipts=report.get("receipts") or [])
        obj = dict(key=key,members=members,views=spec["views"],target=spec["target"],
                   read=dict(offset=start,length=length),digest=pin,answer=answer,
                   coverage=coverage,assemblies=report["assemblies"],gaps=s.get("gaps") or [])
        assert str(root) not in json.dumps(obj)
        suite.append(obj)
        print("IT04b case",key,len(members),length,len(outputs),s["written"],
              coverage["direct"],coverage["rebuilt"],coverage["missing"],flush=True)


def generate(exe,path):
    suite = []
    with ZipFile(path,"x",compression=ZIP_DEFLATED,compresslevel=1) as z:
        for key,make,args in cases():
            freeze(exe,z,key,suite,make,args)
        data = json.dumps(dict(format="dre-storage/1",cases=suite),separators=(",",":")).encode()
        add(z,"storage.json",data)
    with path.open("rb") as f:
        pin = file_digest(f,"sha256").hexdigest()
    print("IT04b packed",len(suite),sum(m["size"] for s in suite for m in s["members"]),
          len(data),path.stat().st_size,pin,flush=True)
    return pin


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or os.geteuid()==0 or len(sys.argv)!=3:
        raise SystemExit("use the private unprivileged Linux lab with the CLI and a new output path")
    os.umask(0o077)
    generate(Path(sys.argv[1]).resolve(strict=True),Path(sys.argv[2]))
