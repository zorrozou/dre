"""IT04c. Freeze native LVM2 checks without activating volumes."""
from hashlib import file_digest,shake_256
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory
from zipfile import ZipFile

from acceptance import digest,record
from lvm import M,PE,START,change,group,pv,segment,stripe,uuid,volume
from lvmread import graph,install,logical,metadata
import lvmsnapshot as classic
import lvmthin as thin
from mdten import compare
from storage import source_hash,storage_job
from storage_pack import WINDOW,add,clipped

DEV = 3*M


def layout(root,mode):
    body = record()
    linear = [(0,1,PE,[(1,4)]),(1,2,PE,[(0,1)])]
    stripes = [(0,1,PE,[(1,4)]),(1,2,4096,[(0,7),(2,3)]),
               (3,3,8192,[(1,9),(2,11),(0,5)]),(6,1,PE,[(0,1)])]
    solo = [(0,1,PE,[(0,16)])]
    main = linear if mode=="linear" else stripes
    layout = solo if mode=="solo" else main
    pos = {"linear":PE-103,"small":PE-115,"large":3*PE-115,"absent":PE-115,"solo":53}[mode]
    size = sum(row[1] for row in layout)*PE
    volumes = [volume("home",metadata(main)),volume("solo",metadata(solo))]
    meta = group(count=3,lvs=volumes,dev=DEV)
    paths = {n:pv(root,f"p{n}",n,meta,sector=n,dev=DEV) for n in range(3)
             if n!=2 or mode not in ("absent","solo")}
    ref = bytearray(shake_256(b"cross-segment").digest(size))
    ref[pos:pos+len(body)] = body
    pieces = logical(ref,layout)
    install(paths,pieces)
    starts = {n:n*171+73 for n in paths}
    for n,path in paths.items():
        data = path.read_bytes()
        path.chmod(0o600)
        path.write_bytes(b"!"*starts[n]+data+b"outside")
        path.chmod(0o400)
    spec = graph(paths,"solo" if mode=="solo" else "home",size,prefix=starts,dev=DEV)
    losses = [(a,a+len(b)) for a,d,_,b in pieces if d not in paths]
    return dict(spec=spec,ref=ref,body=body,pos=pos,losses=losses)


def choose(root,mode):
    body = record()
    data = (b"leading"+body).ljust(PE,b".")
    lvs = [volume("home",[stripe(0,1,[("pv0",2)])])]
    if mode in ("raid","cache"):
        lvs.append(volume("other",[segment(0,1,mode)]))
    text = group(lvs=lvs,dev=DEV)
    opts,extra = {},{}
    newer = group(seq=11,lvs=lvs,dev=DEV) if mode=="pin" else text
    if mode=="backup":
        extra["areas"] = []
    elif mode=="secondary":
        extra["areas"] = [(4096,START-4096,[(512,text,0)]),(DEV-PE,PE,[(512,text,0)])]
    paths = {0:pv(root,"one",0,text,dev=DEV,**extra),1:pv(root,"two",1,newer,dev=DEV,**extra)}
    if mode=="secondary":
        for p in paths.values():
            change(p,4096+4)
    if mode=="duplicate":
        paths[2] = pv(root,"foreign",0,group(ident="beta",count=1,dev=DEV),ident="beta",dev=DEV)
        change(paths[2],START+2*PE,b"foreign")
    if mode in ("duplicate","pin"):
        opts.update(vg=uuid("alpha"),sequence=7,digest=digest(text))
    if mode=="backup":
        config = group(seq=6,lvs=lvs,dev=DEV)[:-1]
        paths[2] = root/"saved"
        paths[2].write_bytes(config)
        paths[2].chmod(0o400)
        opts.update(backup="disk2",vg=uuid("alpha"),sequence=6,digest=digest(config))
    change(paths[0],START+2*PE,data)
    return dict(spec=graph(paths,length=PE,params=opts),ref=data,body=body,pos=7,losses=[])


def snapshot(root,mode):
    current,old,body,cow,_ = classic.basecase()
    paths = classic.image(root,current,cow,dev=DEV)
    base = mode=="base"
    spec = graph(paths,"base" if base else "prior",len(old))
    losses = []
    if mode=="cow":
        spec["members"][1]["gaps"] = [dict(offset=START+3*classic.UNIT-66,length=37)]
        losses.append((classic.UNIT-66,classic.UNIT-29))
    return dict(spec=spec,ref=current if base else old,body=None if base else body,
                pos=classic.UNIT-113,losses=losses)


def compact(root,mode):
    # Device 1 has no current mapping at the old content. Devices 3
    # and 5 share the block before the second block diverges.
    body = record()
    size = 5*PE
    tables = {1:{4:6},3:{1:9,2:10,4:6},5:{1:9,2:11,4:6}}
    data = bytearray(16*PE)
    data[6*PE:7*PE] = bytes([25])*PE
    pos = 2*PE-113
    data[10*PE-113:10*PE-113+len(body)] = body
    data[11*PE:12*PE] = bytes([64])*PE
    external = mode.startswith("external")
    dev = 1 if mode in ("dropped","external","external-lost") else 5 if mode=="fork" else 3
    if external:
        ext = bytearray(b"A"*(4*PE))
        ext[pos:pos+len(body)] = body
    else:
        ext = b""
    meta = thin.metadata(root,tables,blocks=16)
    vols = [("home",1,size,'    external_origin = "ext"' if external else ""),
            ("prior",3,size,'    origin = "home"'),("fork",5,size,'    origin = "prior"')]
    paths = thin.install(root,meta,data,vols,external=ext or None,dev=6*M)
    name = next(n for n,d,_,_ in vols if d==dev)
    ref,zero = thin.expected(tables[dev],data,size,ext)
    losses = []
    if mode=="external-lost":
        del paths[2]
        losses = [(0,len(ext))]
    spec = graph(paths,name,size)
    if mode=="gap":
        spec["members"][1]["gaps"] = [dict(offset=START+10*PE-44,length=23)]
        losses = [(2*PE-44,2*PE-21)]
    known = body if mode in ("prior","gap","external") else None
    return dict(spec=spec,ref=ref,body=known,pos=pos,losses=losses,zero=zero)


def cases():
    for mode,key in zip(("linear","small","large","absent","solo"),("19","20","20","21","21"),strict=True):
        yield "s"+key+"-"+mode,layout,mode
    for key,mode in (("22","duplicate"),("22","pin"),("23","secondary"),("23","backup"),
                     ("36","raid"),("37","cache")):
        yield "s"+key+"-"+mode,choose,mode
    for key,mode in (("34","base"),("34","prior"),("38","cow")):
        yield "s"+key+"-"+mode,snapshot,mode
    for key,mode in (("35","fork"),("39","external"),("39","external-lost"),
                     ("40","dropped"),("40","prior"),("41","gap")):
        yield "s"+key+"-"+mode,compact,mode


def freeze(exe,z,key,make,mode):
    with TemporaryDirectory() as name:
        root = Path(name)
        item = make(root,mode)
        spec,ref = item["spec"],item["ref"]
        start,length = item.get("read",(0,len(ref)))
        losses = item["losses"]
        opts = ["--driver","lucene","--allow-partial","--read",f"{start}:{length}","--window",WINDOW]
        if mode in ("absent","cow","gap"):
            rule = root/"rule.json"
            rule.write_text(json.dumps(dict(name="span",header_hex=item["body"][:8].hex(),
                                            fixed_bytes=len(item["body"]))))
            opts[:2] = ["--rule",rule]
        report,outputs = storage_job(exe,root,spec,opts,replay=False)
        zero = item.get("zero",0)
        compare(root,report,ref[start:start+length],clipped(losses,start,length),
                rebuilt=item.get("rebuilt",0),zero=zero,read_offset=start)
        pos,body = item["pos"],item["body"]
        if body is None:
            assert not outputs,key
        else:
            hits = clipped(losses,pos,len(body))
            if not hits:
                assert outputs==[body],key
            else:
                assert outputs!=[body],key
                covered = bytearray(len(body))
                for row,data in zip(report.get("receipts") or [],outputs,strict=True):
                    at = row["logical"]["offset"]
                    assert body[at:at+len(data)]==data
                    assert not clipped(hits,at,len(data)) and not any(covered[at:at+len(data)])
                    covered[at:at+len(data)] = b"\x01"*len(data)
                assert sum(covered)==len(body)-sum(b-a for a,b in hits),(key,len(body),sum(covered),hits)
        info, = report["lvm_assemblies"]
        assert info["selection"]=={"backup":"external","pin":"pinned"}.get(mode,"committed")
        assert info["length"]==len(ref)
        if "thin" in info:
            assert info["thin"]["capture_consistency"]=="unverified"
        if mode=="prior" and make is snapshot:
            x, = report["candidates"]
            assert [p["mapping"]["kind"] for p in x["content"]]==["snapshot-cow","snapshot-origin","snapshot-cow"]
        for x in report.get("candidates") or []:
            assert x["storage_version"]==info["storage_version"]
        s = report["summary"]
        assert s["status"]==("partial" if losses else "completed")
        plan = json.loads((root/"plan.json").read_text())
        file = root/"work"/("job-"+plan["id"])/"state.json"
        pin = json.loads(file.read_text())["body"]["source_digest"]
        members,reads = [],{}
        for i,member in enumerate(spec["members"]):
            source = Path(member["path"])
            members.append(dict(id=member["id"],size=source.stat().st_size,sha256=source_hash(source),
                                gaps=member.get("gaps",[])))
            if "read" in member:
                reads[member["id"]] = member["read"]
            add(z,key+"/"+str(i),source.read_bytes())
        answer = dict(algorithm=plan["algorithm"],status=s["status"],written=s["written"],
                      candidates=report.get("candidates") or [],receipts=report.get("receipts") or [])
        obj = dict(key=key,members=members,reads=reads,views=spec["views"],target=spec["target"],
                   read=dict(offset=start,length=length),digest=pin,answer=answer,
                   coverage=report["coverage"],lvm=report["lvm_assemblies"],gaps=s.get("gaps") or [])
        assert str(root) not in json.dumps(obj)
        print("IT04c case",key,len(members),length,len(outputs),s["written"],
              report["coverage"]["direct"],zero,report["coverage"]["missing"],flush=True)
        return obj


def generate(exe,path):
    with ZipFile(path,"x") as z:
        suite = [freeze(exe,z,key,make,mode) for key,make,mode in cases()]
        data = json.dumps(dict(format="dre-lvm/1",cases=suite),separators=(",",":")).encode()
        add(z,"storage.json",data)
    with path.open("rb") as f:
        pin = file_digest(f,"sha256").hexdigest()
    print("IT04c packed",len(suite),sum(m["size"] for s in suite for m in s["members"]),
          len(data),path.stat().st_size,pin,flush=True)
    return pin


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or os.geteuid()==0 or len(sys.argv)!=3:
        raise SystemExit("use the private unprivileged Linux lab with the CLI and a new output path")
    os.umask(0o077)
    generate(Path(sys.argv[1]).resolve(strict=True),Path(sys.argv[2]))
