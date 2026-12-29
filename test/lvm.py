"""Controlled LVM2 labels and text areas on regular files. No activation."""
from pathlib import Path
import binascii
import hashlib
import json
import os
import struct
import subprocess
import sys
import tempfile

from acceptance import cli, digest

K = 1024
M = 1024*K
DEV = 8*M
PE = 64*K
START = M
MDA = 4096
MAGIC = b" LVM2 x[5A%r0N*>"
INIT = 0xf597a6cf


def checksum(data):
    return binascii.crc32(data, INIT ^ 0xffffffff) ^ 0xffffffff


def uuid(name):
    raw = hashlib.sha256(name.encode()).hexdigest()[:32]
    return "-".join(raw[i:j] for i,j in ((0,6),(6,10),(10,14),(14,18),(18,22),(22,26),(26,32)))


def group(name="labvg", ident="alpha", seq=7, count=2, lvs=None, dev=DEV, start=START, pe=PE):
    text = [f'{name} {{',f' id = "{uuid(ident)}"',f' seqno = {seq}', ' format = "lvm2"',
            ' status = ["RESIZEABLE", "READ", "WRITE"]', ' flags = []',
            f' extent_size = {pe//512}', ' max_lv = 0', ' max_pv = 0', ' metadata_copies = 0',
            ' physical_volumes {']
    for i in range(count):
        text.extend([f'  pv{i} {{',f'   id = "{uuid(ident+"-pv"+str(i))}"',
                     f'   device = "/untrusted/disk-{i}" # hint only',
                     '   status = ["ALLOCATABLE"]', '   flags = []',
                     f'   dev_size = {dev//512}', f'   pe_start = {start//512}',
                     f'   pe_count = {(dev-start)//pe-1}', '  }'])
    text.append(' }')
    if lvs is None:
        lvs = [volume("home",[stripe(0,3,[("pv0",0)])])]
    if lvs:
        text.append(' logical_volumes {')
        text.extend(lvs)
        text.append(' }')
    text.extend(['}', '', 'contents = "Text Format Volume Group"', 'version = 1',
                 'description = "DRE fixture"', 'creation_host = "lab"', 'creation_time = 1710000000'])
    return ("\n".join(text)+"\n\0").encode()


def volume(name, segments, visible=True):
    text = [f'  {name} {{', f'   id = "{uuid("LV-"+name)}"',
            '   status = ["READ", "WRITE"'+(', "VISIBLE"' if visible else '')+']',
            '   flags = []', f'   segment_count = {len(segments)}']
    for i,segment in enumerate(segments):
        text.extend([f'   segment{i+1} {{',segment,'   }'])
    return "\n".join(text+['  }'])


def segment(start,count,kind,extra=""):
    return f'    start_extent = {start}\n    extent_count = {count}\n    type = "{kind}"\n'+extra


def stripe(start,count,columns,unit=4096):
    params = f'    stripe_count = {len(columns)}\n'
    if len(columns)>1:
        params += f'    stripe_size = {unit//512}\n'
    params += '    stripes = [\n     '+',\n     '.join(f'"{name}", {at}' for name,at in columns)+'\n    ]'
    return segment(start,count,"striped",params)


def label(pvid,areas,sector=1,dev=DEV,start=START):
    b = bytearray(512)
    struct.pack_into("<8sQII8s32sQ",b,0,b"LABELONE",sector,0,32,b"LVM2 001",pvid.replace("-","").encode(),dev)
    struct.pack_into("<QQ",b,72,start,0)
    pos = 104
    for base,size in areas:
        struct.pack_into("<QQ",b,pos,base,size)
        pos += 16
    struct.pack_into("<II",b,pos+16,2,1)
    struct.pack_into("<I",b,16,checksum(b[20:]))
    return b


def area(f,base,size,locations):
    b=bytearray(512)
    struct.pack_into("<I16sIQQ",b,0,0,MAGIC,1,base,size)
    for i,(at,data,flags) in enumerate(locations):
        assert at>=512 and at<size and len(data)<=size-512
        struct.pack_into("<QQII",b,40+i*24,at,len(data),checksum(data),flags)
        f.seek(base+at)
        first=min(size-at,len(data))
        f.write(data[:first])
        if first<len(data):
            f.seek(base+512)
            f.write(data[first:])
    struct.pack_into("<I",b,0,checksum(b[4:]))
    f.seek(base)
    f.write(b)


def pv(root,name,index,metadata,*,ident="alpha",sector=1,dev=DEV,start=START,areas=None):
    path = root/name
    if areas is None:
        areas = [(MDA,start-MDA,[(512,metadata,0)])]
    with path.open("xb") as f:
        f.truncate(dev)
        f.seek(sector*512)
        f.write(label(uuid(ident+"-pv"+str(index)),[(pos,n) for pos,n,_ in areas],sector,dev,start))
        for pos,n,locations in areas:
            area(f,pos,n,locations)
    path.chmod(0o400)
    return path


def pvck(path,kind):
    # An empty scan directory and --driverloaded n prevent host activation.
    scan=path.parent/"empty-scan"
    scan.mkdir(exist_ok=True)
    cfg=f'devices {{ use_devicesfile=0 scan=[ "{scan}" ] }}'
    run=subprocess.run(["pvck","--driverloaded","n","--config",cfg,"--dump",kind,str(path)],
                       env={**os.environ,"LC_ALL":"C"},capture_output=True,text=True,timeout=12)
    if run.returncode:
        raise AssertionError((run.returncode,run.stderr[-600:],run.stdout[-1400:]))
    return run.stdout


def inspect(exe, root, paths, *extra, fail=False, gaps=None, controls=None):
    members = []
    for i,path in enumerate(paths):
        m = dict(path) if isinstance(path,dict) else dict(id="pvinput"+str(i), path=str(path))
        if gaps and i in gaps:
            m["gaps"] = [dict(offset=start,length=n) for start,n in gaps[i]]
        members.append(m)
    with tempfile.TemporaryDirectory(dir=root) as w:
        wd=Path(w)
        work,out,plan=wd/"work",wd/"out",wd/"plan"
        work.mkdir()
        out.mkdir()
        plan.write_text(json.dumps(dict(members=members)))
        args=("plan","--storage",plan,"--work",work,"--output",out,"--inspect-lvm",*extra)
        p=cli(exe,*args)
        plan.write_text(json.dumps(dict(members=members[::-1])))
        assert p==cli(exe,*args)
        key=p["id"]
        p["request"]["lvm_history"]=not p["request"].get("lvm_history",False)
        plan.write_text(json.dumps(p))
        cli(exe,"run","--plan",plan,"--approve",key,fail=True)
        assert not list(work.iterdir())
        p["request"]["lvm_history"]=not p["request"]["lvm_history"]
        plan.write_text(json.dumps(p))
        auth=("--plan",plan,"--approve",key)
        s=cli(exe,"run",*auth,fail=fail)
        assert not list(out.iterdir())
        if fail:
            return
        assert s["delivered"]==s["scanned"]==s["written"]==0
        query=("query","--work",work,"--job",key)
        r=cli(exe,*query)
        assert not r["candidates"] and not r["receipts"]
        assert r["summary"]==s and "/untrusted/" not in json.dumps(r)
        cli(exe,"resume",*auth)
        after=cli(exe,*query)
        assert after["lvm"]==r["lvm"]
        assert after["summary"]["read_bytes"]==2*s["read_bytes"]
        if controls:
            controls(exe,work,auth,query,key)
        return s,r["lvm"]


def metadata(exe):
    data=group()
    with tempfile.TemporaryDirectory() as tmp:
        root=Path(tmp)
        paths=[pv(root,"source"+str(i),i,data) for i in (1,0)]
        orig=[digest(p.read_bytes()) for p in paths]
        for i,path in enumerate(paths):
            info=pvck(path,"headers")
            assert "CHECK:" not in info and "vgname labvg seqno 7" in info
            assert f"0x{checksum(data):08x}" in info
            assert uuid("alpha-pv"+str(1-i)).replace("-","") in info
            assert data[:-1].decode() in pvck(path,"metadata")
        n=2*(2048+512+len(data))
        s,inv=inspect(exe,root,paths)
        assert s["read_bytes"]==n and s["status"]=="completed"
        assert inv["status"]=="consistent" and len(inv["groups"])==1
        vg=inv["groups"][0]
        assert vg["id"]==uuid("alpha") and vg["extent_bytes"]==PE and vg["sequence"]==7
        assert vg["digest"]==digest(data)
        assert [p["input"] for p in vg["physical_volumes"]]==["pvinput1","pvinput0"]
        assert vg["logical_volumes"][0]["size"]==3*PE
        inspect(exe,root,paths,"--max-read",n-1,fail=True)
        assert orig==[digest(p.read_bytes()) for p in paths]
        print("LVM2 pvck labels and text, two PVs,",n,"bytes, identity, budget and replay passed",flush=True)
    with tempfile.TemporaryDirectory() as tmp:
        root=Path(tmp)
        first=(MDA,START-MDA,[(START-MDA-512,data,0)])
        second=(DEV-PE,PE,[(512,data,0)])
        p=pv(root,"wrapped",0,data,areas=[first,second])
        q=pv(root,"nometadata",1,data,sector=3,areas=[])
        lines=pvck(p,"headers")
        assert lines.count("vgname labvg seqno 7")==2 and "CHECK:" not in lines
        assert data[:-1].decode() in pvck(p,"metadata")
        s,inv=inspect(exe,root,[p,q])
        assert s["status"]=="completed" and s["lvm_versions"]==1
        assert inv["inputs"][1]["label_sector"]==3
        assert inv["inputs"][0]["metadata_areas"][0]["copies"][0]["ranges"]==[
            dict(offset=START-512,length=512),dict(offset=MDA+512,length=len(data)-512)]
        assert inv["groups"][0]["committed_by"]==["pvinput0"]
        assert inv["groups"][0]["physical_volumes"][1]["input"]=="pvinput1"
        assert s["read_bytes"]==4096+2*(512+len(data))
        print("LVM2 circular record, second MDA and member without local metadata passed",flush=True)


def change(path,at,payload=None):
    path.chmod(0o600)
    with path.open("r+b") as f:
        f.seek(at)
        if payload is None:
            payload=bytes([f.read(1)[0]^1])
            f.seek(at)
        f.write(payload)
    path.chmod(0o400)


def history(exe):
    with tempfile.TemporaryDirectory() as tmp:
        root=Path(tmp)
        before,current,pending=group(seq=5),group(seq=6),group(seq=7)
        a=pv(root,"a",0,current,areas=[(MDA,START-MDA,[(512,current,0),(4096,pending,0)])])
        b=pv(root,"b",1,current)
        change(a,MDA+8192,before)
        n,inv=inspect(exe,root,[a,b])
        assert [(g["sequence"],g["status"]) for g in inv["groups"]]==[(6,"consistent"),(7,"observation")]
        s,inv=inspect(exe,root,[a,b],"--lvm-history")
        assert s["read_bytes"]-n["read_bytes"]==2*(START-MDA-512)
        assert [(g["sequence"],g["status"]) for g in inv["groups"]]==[(5,"observation"),(6,"consistent"),(7,"observation")]
        records=inv["inputs"][0]["metadata_areas"][0]["copies"]
        assert [(r["kind"],r["status"]) for r in records]==[("commit","verified"),("precommit","verified"),("history","unverified")]
        assert len(inv["groups"][1]["committed_by"])==2
        assert "committed_by" not in inv["groups"][0] and "committed_by" not in inv["groups"][2]
        print("LVM2 history 5, commit 6, precommit 7 kept separate and authorization bound",flush=True)


def alternatives(exe):
    data=group()
    cases=("two-vgs","clone","same-sequence","newer","foreign","dual",
           "label","bad-sector","bad-mda","bad-crc","bad-text","bad-offset","ignored","duplicate-label",
           "bad-pv-ref","bad-lv-size","bad-grammar","precommit-only","missing-pv","gap",
           "backup","backup-foreign","backup-newer","backup-label")
    for case in cases:
        with tempfile.TemporaryDirectory() as tmp:
            root=Path(tmp)
            args=[]
            gaps={}
            beta=group(ident="beta")
            other=data
            if case=="same-sequence":
                other=group(lvs=[volume("home",[stripe(0,3,[("pv1",1)])])])
            if case=="newer":
                other=group(seq=120)
            if case=="foreign":
                other=beta
            if case in ("bad-pv-ref","bad-lv-size","bad-grammar"):
                other=data.replace(b'"pv0", 0',b'"pv5", 0') if case=="bad-pv-ref" else data.replace(b"extent_count = 3",b"extent_count = 0")
                if case=="bad-grammar":
                    other=data.replace(b"seqno = 7",b"seqno = 7 seqno = 8")
            if case=="dual":
                areas=[(MDA,START-MDA,[(512,data,0)]),(DEV-PE,PE,[(512,group(seq=8),0)])]
            elif case=="ignored":
                areas=[(MDA,START-MDA,[(512,group(seq=19),1)])]
            elif case=="precommit-only":
                areas=[(MDA,START-MDA,[(512,data,0),(4096,group(seq=9),0)])]
            elif case in ("backup","backup-foreign","backup-label"):
                areas=[]
            else:
                areas=None
            a=pv(root,"a",0,data,areas=[] if case in ("backup","backup-foreign","backup-label") else None)
            b=pv(root,"b",0 if case=="clone" else 1,other,areas=areas)
            paths=[a,b]
            if case=="two-vgs":
                paths.extend(pv(root,"beta"+str(i),i,beta,ident="beta") for i in range(2))
            elif case=="label":change(b,512+16)
            elif case=="bad-sector":change(b,512+8)
            elif case=="bad-mda":change(b,MDA+4)
            elif case=="bad-crc":change(b,MDA+512+35)
            elif case=="bad-text":
                change(b,MDA+512,b"NOT A GROUP")
            elif case=="bad-offset":
                with b.open("rb") as f:
                    f.seek(MDA)
                    header=bytearray(f.read(512))
                struct.pack_into("<Q",header,40,2**64-512)
                struct.pack_into("<I",header,0,checksum(header[4:]))
                change(b,MDA,header)
            elif case=="duplicate-label":change(b,1536,label(uuid("alpha-pv1"),[(MDA,START-MDA)],3))
            elif case=="precommit-only":change(b,MDA+512)
            elif case=="missing-pv":paths=[a]
            elif case=="gap":gaps={1:[(MDA+512+10,1)]}
            elif case.startswith("backup"):
                backup=root/"offline"
                raw={"backup-foreign":beta,"backup-newer":group(seq=99)}.get(case,data)
                backup.write_bytes(raw.rstrip(b"\0"))
                backup.chmod(0o400)
                paths.append(backup)
                args=["--lvm-backup","pvinput2"]
                if case=="backup-label":
                    change(b,512+16)
            s,inv=inspect(exe,root,paths,*args,gaps=gaps)
            assert s["status"]=="partial",(case,s)
            groups=inv["groups"]
            known=next((g for g in groups if g["digest"]==digest(data)),None)
            if case=="two-vgs":
                assert len(groups)==2 and len({g["id"] for g in groups})==2
                assert [g["name"] for g in groups]==["labvg","labvg"]
                assert all(g["status"]=="consistent" for g in groups)
                assert set(known["committed_by"])=={"pvinput0","pvinput1"}
            if case in ("newer","same-sequence","dual"):
                assert len(groups)==2 and all(g["status"]=="ambiguous" for g in groups)
                assert not known["physical_volumes"][1].get("input")
            if case in ("foreign","ignored","precommit-only"):
                assert len(groups)==2 and any(g["status"]=="observation" for g in groups)
            if case=="foreign":
                assert not known["physical_volumes"][1].get("input")
            if case=="clone":
                assert known["status"]=="ambiguous" and not known["physical_volumes"][0].get("input")
            if case in ("label","bad-sector","duplicate-label","missing-pv"):
                assert known["status"]=="degraded" and not known["physical_volumes"][1].get("input")
            if case in ("bad-mda","bad-crc","bad-text","bad-offset","bad-grammar","gap"):
                assert known["committed_by"]==["pvinput0"]
                assert inv["inputs"][1]["metadata_areas"][0]["status"]==("unavailable" if case=="gap" else "invalid")
            if case in ("bad-pv-ref","bad-lv-size"):
                alt=next(g for g in groups if g["digest"]==digest(other))
                assert alt["logical_volumes"][0]["issues"]
            if case.startswith("backup"):
                ref=next(g for g in groups if "backup" in g)
                assert ref["backup"]=="pvinput2" and ref["status"]=="external"
                assert "committed_by" not in ref
                assert inv["inputs"][-1]["backup"]["status"]=="external"
                bound=[x for x in ref["physical_volumes"] if x.get("input")]
                assert len(bound)=={"backup":2,"backup-label":1,"backup-foreign":0,"backup-newer":0}[case]
                if case=="backup-newer":
                    assert known["status"]=="consistent" and known["sequence"]==7
    print("LVM2",len(cases),"same-name, epoch, clone, corruption, unsupported, gap and backup cases passed",flush=True)


def options(exe):
    with tempfile.TemporaryDirectory() as tmp:
        root=Path(tmp)
        p=pv(root,"a",0,group())
        work,out=root/"work",root/"out"
        work.mkdir()
        out.mkdir()
        for args in (["--inspect-lvm","--inspect-md"],["--lvm-history"],["--inspect-lvm","--lvm-backup","none"],
                     ["--inspect-lvm","--driver","xfs"],["--inspect-lvm","--layout"],["--inspect-lvm","--allow-partial"]):
            cli(exe,"plan","--source",p,"--work",work,"--output",out,*args,fail=True)
        assert not list(work.iterdir()) and not list(out.iterdir())


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or os.geteuid()==0:
        raise SystemExit("Requires isolated non-root remote lab")
    exe=Path(sys.argv[1]).resolve()
    metadata(exe)
    history(exe)
    alternatives(exe)
    options(exe)
