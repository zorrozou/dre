"""Position-checked replay across an MD striped or replicated PV."""
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from external_replay import check, entries, erase, NAMES, originals
from extjournal import SIZE
from lvm import M, START
from md import START as MD
from mdread import graph
from replay_device import frames, pair
from replay_point import at
from replay_raid import ARGS, BS, CHUNK, source, refused
from restart import Job, compare
from siblings import DEV, attach
from xfsdevices import require_lab


def stripes(raw,layout):
    # The first zone consumes an odd number of chunks. In the middle
    # zone the original order begins on slot 2 and the alternate on 1.
    total = DEV//CHUNK
    order = [0,1,2]*5119 + ([2,1] if layout==1 else [1,2])*2560 + [2]*1027
    if layout==0:
        order = [0,1,2]*(total//3)
    assert len(order)==total==21504
    disks = [bytearray() for _ in range(3)]
    addresses = []
    for i,slot in enumerate(order):
        addresses.append([(slot,len(disks[slot]))])
        disks[slot].extend(raw[i*CHUNK:(i+1)*CHUNK])
    return disks,addresses


def replicas(raw,width,layout):
    # Generate complete physical rows, then rotate each band. The map
    # from logical bytes back to each copy is built while writing rows.
    total = DEV//CHUNK
    near,far = layout&255,(layout>>8)&255
    group = near*far if layout>>17 else width
    assert total*near%width==0 and width%group==0
    count = total*near//width
    primary = [i for i in range(total) for _ in range(near)]
    disks = [bytearray() for _ in range(width)]
    addresses = [[] for _ in range(total)]
    rows = [(n,k) for n in range(count) for k in range(far)]
    if layout&65536==0:
        rows.sort(key=lambda v:v[1])
    for n,k in rows:
        line = primary[n*width:(n+1)*width]
        for base in range(0,width,group):
            part = line[base:base+group]
            shift = k*near%group
            for j,index in enumerate(part[-shift:]+part[:-shift]):
                slot = base+j
                addresses[index].append((slot,len(disks[slot])))
                disks[slot].extend(raw[index*CHUNK:(index+1)*CHUNK])
    assert all(len(set(q for q,_ in row))==len(row)==near*far for row in addresses)
    return disks,addresses


def members(root,disks,level,layout,absent=(),**kw):
    capacities = list(map(len,disks))
    a = graph(root,disks,DEV,level=level,unit=CHUNK,layout=layout,
              flags=4096 if level==0 and layout else 0,
              component=min(capacities),span=max(capacities)+2*M,absent=absent,**kw)
    return attach(a,["array"])


def origins(r,addresses,absent,level,layout):
    assembly, = r["assemblies"]
    assert assembly["level"]==level and assembly["view"]=="array"
    zones = assembly.get("zones",[])
    if level==0 and layout:
        assert [q["slots"] for q in zones]==[[0,1,2],[1,2],[2]]
        assert zones[1]["shift"]==int(layout==1)
    else:
        assert len(zones)==int(level==0)
    methods = set()
    for item in r["candidates"]:
        pos = 0
        for x in item["content"]:
            a,n = x["offset"],x["length"]
            assert a==pos and n>0
            pos += n
            if x["state"]=="known_zero":
                continue
            run, = [q for q in item["file"]["runs"] if q["offset"]<=a<q["offset"]+q["length"]]
            assert x["state"]=="data" and run["member"]=="wal"
            assert a+n<=run["offset"]+run["length"]
            absolute = START+SIZE+run["physical"]+a-run["offset"]
            index,rem = divmod(absolute,CHUNK)
            assert rem+n<=CHUNK
            copies = {slot:MD+address+rem for slot,address in addresses[index]}
            live = {"leaf"+str(s):v for s,v in copies.items() if s not in absent}
            assert live[x["source_id"]]==x["physical"]
            if level==0:
                assert "derivation" not in x
                methods.add("direct")
                continue
            proof = x["derivation"]
            assert proof["view"]=="array"
            expect = "mirror-agreement" if len(live)==len(copies) else "mirror-fallback"
            assert proof["method"]==expect
            methods.add(expect)
            assert len(proof["inputs"])==len(copies)
            assert {q["slot"] for q in proof["inputs"]}==set(copies)
            for q in proof["inputs"]:
                slot = q["slot"]
                assert q["role"]=="mirror"
                if slot in absent:
                    assert q["state"]=="missing" and not q.get("source_id")
                else:
                    assert q["state"]=="data" and q["source_id"]=="leaf"+str(slot)
                    assert q["physical"]==copies[slot]
        assert pos==item["file"]["size"]
    return methods

def positive(exe,old,raw,y,points,ids):
    cases = [(0,3,n,[]) for n in (0,1,2)]
    cases += [(10,4,0x102,[]),(10,4,0x102,[0,3]),(10,3,0x102,[1]),
              (10,4,0x201,[2]),(10,4,0x10201,[0,2]),(10,4,0x40201,[0,2]),
              (10,4,0x202,[0,1,3])]
    methods = set()
    files = size = 0
    for level,width,layout,absent in cases:
        with TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            disks,addresses = stripes(raw,layout) if level==0 else replicas(raw,width,layout)
            spec = members(root,disks,level,layout,absent)
            j = Job(exe,None,root/"work",spec,ARGS)
            p = j.plan(*at(points[3]),"--save-index")
            assert "+lvm-md-stripes/1" in p["algorithm"]
            if old:
                before = Job(old,None,root/"prior",spec,ARGS)
                earlier = before.plan(*at(points[3]),"--save-index")
                assert "+lvm-md-stripes/1" not in earlier["algorithm"]
                refused(before,earlier,b"grant does not match plan")
                before.exe = exe
                refused(before,earlier)
                j.exe = old
                refused(j,p)
                j.exe = exe
            j.call("run",p)
            r = j.report(p)
            b = j.files(p,r)
            check(r,b,points[3],NAMES,ids,y,direct=False)
            methods.update(origins(r,addresses,absent,level,layout))
            files += len(b)
            size += sum(map(len,b))
            loaded = j.plan(*at(points[3]),"--from-index",r["summary"]["index_id"])
            j.call("run",loaded)
            seen = j.report(loaded)
            compare(seen,r)
            assert seen["summary"]["reused_index"]==r["summary"]["index_id"]
            assert j.files(loaded,seen)==b
    assert methods=={"direct","mirror-agreement","mirror-fallback"}
    assert files==30 and size==479660
    print("IT02e deliveries",len(cases),files,size,"and",len(cases),"index reuses")
    if old:
        print("IT02 stripe baseline",len(cases),"refused",2*len(cases),"cross-version denials")


def rejected(exe,raw,seq):
    # Full absence of one RAID10 replica group cannot be authorized
    # even when only another group is needed for a particular file.
    cases = [(0,1,[1],{}),(0,1,[],{"params":{2:dict(events=36)}}),
             (10,0x102,[0,1],{}),(10,0x201,[0,1],{}),
             (10,0x10201,[1,2],{}),(10,0x40201,[2,3],{}),
             (10,0x102,[],{"params":{1:dict(events=36)}}),
             (10,0x201,[],{"clean":False})]
    for level,layout,absent,kw in cases:
        disks,_ = stripes(raw,layout) if level==0 else replicas(raw,4,layout)
        if level==0 and absent:
            kw["options"] = dict(member_bytes=list(map(len,disks)))
        with TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            spec = members(root,disks,level,layout,absent,**kw)
            j = Job(exe,None,root/"bad",spec,ARGS)
            refused(j,j.plan(*at(seq)))
    print("IT02e refused",len(cases),"unsafe assemblies")


def faults(exe,raw,seq,w,y,places,ids):
    payload, = [n for _,_,a,n in entries(BS,y,w) if a==places["alpha"][0]//BS]
    absolute = START+SIZE+payload*BS+71
    for mode in ("stripe","fallback","unavailable","conflict","majority"):
        level,layout = (0,1) if mode=="stripe" else (10,0x202 if mode=="majority" else 0x10201)
        disks,places_raw = stripes(raw,layout) if level==0 else replicas(raw,4,layout)
        replicas_at = places_raw[absolute//CHUNK]
        gaps = {}
        for i,(slot,address) in enumerate(replicas_at):
            delta = address+absolute%CHUNK
            assert disks[slot][delta]==raw[absolute]
            if mode in ("conflict","majority"):
                if i==0:
                    disks[slot][delta] ^= 1
            elif mode!="fallback" or i==0:
                gaps[slot] = [(delta,73)]
        with TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            spec = members(root,disks,level,layout,holes=gaps)
            j = Job(exe,None,root/"fault",spec,ARGS)
            p = j.plan(*at(seq),"--allow-partial")
            j.call("run",p)
            r = j.report(p)
            files = j.files(p,r)
            if mode=="fallback":
                check(r,files,seq,NAMES,ids,y,direct=False)
                assert any(t.get("derivation",{}).get("method")=="mirror-fallback"
                           for c in r["candidates"] for t in c["content"])
            else:
                assert not files and not r.get("candidates"),(mode,r["filesystems"])
                assert r["filesystems"][0]["status"]=="partial"
    print("IT02e faults 1 fallback 2 missing 2 conflicts including 3-to-1")


def main(exe,old=None):
    require_lab()
    x,_,z,y = pair(BS)
    w = frames(y,BS)
    ids,places,points = originals(BS,x,y,w)
    raw = source(erase(z,BS,places),y)
    positive(exe,old,raw,y,points,ids)
    rejected(exe,raw,points[3])
    faults(exe,raw,points[3],w,y,places,ids)


if __name__=="__main__":
    main(*sys.argv[1:])
