"""ET08h. Read explicit ext4 inode metadata without exporting files."""
from copy import deepcopy
import json
import os
from pathlib import Path
import struct
import sys
from tempfile import TemporaryDirectory

from acceptance import cli,digest
from dirinline import make
from extmeta import fix_super,u16,u32,inode,fix_inode,put16,put32
from partitions import make_table,MIB
from restart import encoded,snapshot
from storage import striped

OPT="--inspect-inode"
GEO="--inspect-geometry"
LIVE="--include-live"


class Inspect:
    def __init__(self,exe,root,raw,storage=False):
        self.exe,self.root,self.raw=exe,root,raw
        self.work,self.path,self.planfile=root/"work",root/"src",root/"plan"
        self.work.mkdir()
        self.path.write_bytes(json.dumps(striped(root,raw,4096,4)).encode() if storage else raw)
        self.path.chmod(0o400)
        self.source=["--storage" if storage else "--source",self.path]

    def plan(self,*args,fail=False,driver="ext4"):
        return cli(self.exe,"plan",*self.source,"--work",self.work,"--driver",driver,*args,fail=fail)

    def query(self,p,*opts,fail=False):
        return cli(self.exe,"query","--work",self.work,"--job",p["id"],*opts,fail=fail)

    def run(self,p,op="run",grant=None,fail=False):
        self.planfile.write_text(json.dumps(p))
        s=cli(self.exe,op,"--plan",self.planfile,"--approve",grant or p["id"],fail=fail)
        if fail:return
        assert not p["request"]["output"] and not p["output_object"]
        assert "+inode-inspection/1" in p["algorithm"]
        r=self.query(p)
        assert r["summary"]==s and s["candidates"]==s["delivered"]==s["written"]==0
        assert not any(r.get(k) for k in ("receipts","trimmed","candidates","raw_fragments","filesystems","directories","allocation"))
        return r["inode_inspection"],s


def numbers(ns):
    return [a for n in ns for a in (OPT,n)]


def reference(path,no,v,geo):
    old=os.getenv("DRE_INODE_REFERENCE")
    if not old:return
    from subprocess import check_output
    ref=json.loads(check_output([sys.executable,"-B",old,path,str(no),"--json"],timeout=10))
    src,r=ref["source"],ref["derived"]
    assert src["inode"]==no and src["byte_offset"]==v["record"]["offset"]
    assert src["group_desc_offset"]==v["descriptor"]["offset"]
    assert src["geometry_evidence"]=="validated"
    for name,key in (("block_size","block_size"),("inode_size","inode_size"),("inodes_per_group","inodes_per_group"),
                     ("inodes_count","inodes"),("group_desc_size","descriptor_size")):
        assert src[name]==geo[key]
    assert {"not_present":"not_stored","verified":"passed"}[src["inode_checksum"]]==v["record_check"]
    assert r["size_bytes"]==v["fields"]["size"]
    for key in ("mode","blocks_lo","links","flags","generation"):
        assert r[key]==v["fields"][key]
    return ref


def checks(exe,raw,truth,block,kind):
    byname={name:int(i) for i,_,name in truth}
    records=sorted(set(byname.values())|{2})
    count=u32(raw,1024)
    ipg=u32(raw,1024+40)
    stride=u16(raw,1024+88)
    desc=max(32,u16(raw,1024+254))
    ref="not_stored" if kind=="inline-old" else "passed"
    deleted={byname[b"gone"],byname[b"late"]}
    with TemporaryDirectory() as d:
        job=Inspect(exe,Path(d),raw)
        bare=job.plan(GEO)
        top,cost=job.run(bare)
        assert cost["read_bytes"]==2048 and top["status"]=="completed" and not top.get("observations")
        geo=top["geometry"]
        assert geo["block_size"]==block and geo["blocks"]==len(raw)//block
        assert geo["inodes"]==count and geo["inode_size"]==stride and geo["inodes_per_group"]==ipg
        assert geo["descriptor_size"]==desc and geo["blocks_per_group"]==u32(raw,1024+32)
        assert geo["superblock_check"]==ref and geo["table_layout"]=="not_requested"
        assert geo["first_ordinary"]==u32(raw,1024+84)
        assert geo["superblock"]==dict(offset=1024,length=1024)
        allnums=records+[8,64,count+1]
        p=job.plan(*numbers(allnums),LIVE)
        assert job.plan(*numbers(reversed(allnums)),LIVE)==p
        assert p["request"]["inspect_inodes"]==sorted(allnums)
        r,s=job.run(p)
        assert s["status"]==r["status"]=="partial"
        assert r["geometry"]==dict(geo,table_layout="checked")
        rows={v["number"]:v for v in r["observations"]}
        assert list(rows)==sorted(allnums)
        assert rows[8]==dict(number=8,state="reserved")
        assert rows[count+1]==dict(number=count+1,state="out_of_range")
        assert rows[64]["state"]=="unused"
        for no in records:
            v=rows[no]
            at=inode(raw,no)
            group,index=divmod(no-1,ipg)
            g=(u32(raw,1024+20)+1)*block+group*desc
            bm=u32(raw,g+4)*block+index//8
            assert v["descriptor"]==dict(offset=g,length=desc)
            assert v["bitmap_byte"]==dict(offset=bm,length=1) and v["bit"]==index%8
            assert bool(raw[bm]&(1<<v["bit"]))==(no not in deleted)
            assert v["state"]=="observed" and v["group"]==group
            assert v["allocation"]==("free" if no in deleted else "allocated")
            assert v["record"]==dict(offset=at,length=stride)
            assert v["descriptor_check"]==v["bitmap_check"]==v["record_check"]==ref
            assert v["fields"]==dict(kind="directory" if no in (2,byname[b"box"],byname[b"sub"]) else "file",
                mode=u16(raw,at),links=u16(raw,at+26),size=u32(raw,at+4)+(u32(raw,at+108)<<32),
                generation=u32(raw,at+100),flags=u32(raw,at+32),blocks_lo=u32(raw,at+28),
                atime_lo=u32(raw,at+8),ctime_lo=u32(raw,at+12),mtime_lo=u32(raw,at+16),dtime_raw=u32(raw,at+20))
            reference(job.path,no,v,geo)
        again,_=job.run(p,"resume")
        assert again==r
        less,light=job.run(job.plan(*numbers(allnums)))
        for item in less["observations"]:
            if item["number"] in records and item["number"] not in deleted:
                assert item["state"]=="live_not_requested" and item["allocation"]=="allocated"
                assert not any(key in item for key in ("record","fields","record_check"))
            else:assert item==rows[item["number"]]
        assert light["read_bytes"]+(len(records)-len(deleted))*stride==s["read_bytes"]
        assert job.path.read_bytes()==raw
        print("ET08h fields",block,kind,len(records),len(deleted),s["read_bytes"],light["read_bytes"],flush=True)



def controls(exe,raw,truth):
    by={k:int(i) for i,_,k in truth}
    live,removed=by[b"one"],by[b"late"]
    start=inode(raw,live)
    at=inode(raw,removed)
    g=(u32(raw,1024+20)+1)*4096
    bm=u32(raw,g+4)*4096
    ids=numbers([removed,live])
    with TemporaryDirectory() as t:
        j=Inspect(exe,Path(t),raw)
        bad=[(OPT,0),(OPT,-1),(OPT,"one"),(OPT,2**64),(OPT,live,OPT,live),numbers(range(1,130)),
             (*ids,"--max-candidates",1),(GEO,LIVE)]
        for opt in bad:j.plan(*opt,fail=True)
        out=j.root/"out"
        out.mkdir()
        for opt in (("--output",out),("--inspect-directories",),("--directory-history",),("--list-only",),("--report-only",),
                    ("--save-index",),("--directory","box"),("--inspect-allocation","0:512"),("--inspect-lvm",),
                    ("--inspect-md",),("--candidate","file"),("--layout",),("--find-volumes",),
                    ("--jobs",2),("--allow-partial",),("--trim",),("--portable-names",),("--max-write",10),
                    ("--method","normal"),("--check-stream","gzip"),("--scan-workers",2),("--match-sha256",digest(raw))):
            j.plan(*ids,*opt,fail=True)
        for driver in ("xfs","ntfs","gzip"):j.plan(*ids,driver=driver,fail=True)
        quiet=j.plan(*ids)
        full=j.plan(*ids,LIVE)
        j.run(full,grant=quiet["id"],fail=True)
        changed=deepcopy(quiet)
        changed["request"]["inspect_inodes"][0]+=1
        j.run(changed,fail=True)
        assert not list(j.work.iterdir()) and not list(out.iterdir())
        got,s=j.run(full)
        fields={v["number"]:v for v in got["observations"]}
        assert s["status"]=="completed"
        snap=j.query(full,"--stats")["snapshot"]
        assert cli(exe,"diagnose","--work",j.work,"--job",full["id"],"--snapshot",snap)["mode"]=="inspection"
        j.query(full,"--directory-tree",fail=True)
        cli(exe,"verify","--plan",j.planfile,"--approve",full["id"],"--snapshot",snap,fail=True)
        ordinary,limited=j.run(quiet)
        assert ordinary["observations"][0]["state"]=="live_not_requested"
        state=j.work/("job-"+quiet["id"])/"state.json"
        original=state.read_bytes()
        for k in range(14):
            wrapper=json.loads(original)
            v=wrapper["body"]
            report=v["report"]
            rows=report["inode_inspection"]["observations"]
            if k==0:rows[0]=fields[live]
            if k==1:rows[1]["number"]+=1
            if k==2:rows.reverse()
            if k==3:rows[1]["record"]["offset"]=len(raw)-1
            if k==4:rows[1]["record_check"]="invalid"
            if k==5:rows[1]["fields"]["links"]=1
            if k==6:v["plan"]["request"]["include_live"]=True
            if k==7:report["summary"]["written"]=1
            if k==8:rows[1]["record"]["offset"]=4096
            if k==9:rows[1]["record"]["offset"]-=256
            if k==10:rows[1]["fields"]["kind"]="directory"
            if k==11:rows[0]["state"]="reserved"
            if k==12:rows[0]["bitmap_byte"]["offset"]+=4096
            if k==13:report["summary"]["status"]="partial"
            wrapper["digest"]=digest(encoded(v))
            bad=encoded(wrapper)
            state.write_bytes(bad)
            j.query(quiet,fail=True)
            j.run(quiet,"resume",fail=True)
            assert state.read_bytes()==bad
        state.write_bytes(original)
        assert j.run(quiet,"resume")[0]==ordinary
        big,stats=j.run(j.plan(*numbers(range(1,129))))
        assert len(big["observations"])==128
        j.run(j.plan(*ids,"--max-read",limited["read_bytes"]-1),fail=True)
        assert j.run(j.plan(*ids,"--max-read",limited["read_bytes"]))[0]==ordinary
        j.run(j.plan(*ids,"--member-sha256","data="+"0"*64),fail=True)
        print("ET08h policy 33 invalid plans, 2 grants, 14 saved reports, 128 rows, read limit and bad digest",flush=True)

    def trial(buf,*opts,storage=False):
        with TemporaryDirectory() as t:
            j=Inspect(exe,Path(t),buf,storage)
            p=j.plan(*ids,LIVE,*opts)
            r,s=j.run(p)
            assert j.run(p,"resume")[0]==r
            if not storage:assert j.path.read_bytes()==buf
            return r

    for target,where in [(live,start),(removed,at)]:
        other=removed if target==live else live
        for i,want in enumerate(("invalid_record","unreadable_record","inconsistent_record","unsupported_record","invalid_record","invalid_record")):
            b=bytearray(raw)
            opts=[]
            if i==0:b[where+12]^=1
            if i==1:opts=["--gap",f"{where+25}:1"]
            if i==2:
                put16(b,where+26,0 if target==live else 2)
                fix_inode(b,target)
            if i==3:
                put16(b,where,0xa1ff)
                fix_inode(b,target)
            if i in (4,5):
                put16(b,where+128,5 if i==4 else 252)
                fix_inode(b,target)
            r=trial(b,*opts)
            rows={v["number"]:v for v in r["observations"]}
            assert r["status"]=="partial" and rows[other]==fields[other]
            assert rows[target]["state"]==want and "fields" not in rows[target]
    for where,want in [(bm,"unknown_allocation"),(g,"invalid_descriptor"),(1024,None)]:
        for damaged in (False,True):
            b=bytearray(raw)
            pos=where+8
            opts=[]
            if damaged:b[pos]^=1
            else:opts=["--gap",f"{pos}:1"]
            r=trial(b,*opts)
            assert r["status"]=="partial"
            if want is None:
                assert not r.get("observations") and not r.get("geometry")
            else:
                needed="table_unavailable" if where==g and not damaged else want
                assert all(v["state"]==needed and not v.get("fields") and not v.get("record") for v in r["observations"]),r
    print("ET08h evidence 12 local faults with neighbour retained, 6 upper-level faults withheld",flush=True)
    for creator in (1,2,0xffffffff):
        b=bytearray(raw)
        put32(b,1024+72,creator)
        fix_super(b)
        r=trial(b)
        assert r["geometry"]["creator_os"]==creator and r["geometry"]["table_layout"]=="unsupported_creator"
        assert all(row==dict(number=n,state="table_unavailable") for row,n in zip(r["observations"],sorted([removed,live])))
    print("ET08h creator 3 incompatible record layouts withheld",flush=True)
    stamp=("--member-sha256","data="+digest(raw))
    assert trial(b"x"*513+raw+b"end","--read",f"513:{len(raw)}",*stamp)==got
    assert trial(raw,storage=True)==got
    for kind in ("dos","gpt"):
        disk,_=make_table(512,kind,"start=2048,size=131072,type=linux\n",size=68*MIB)
        disk[MIB:MIB+len(raw)]=raw
        assert trial(disk,"--partition",1,*stamp)==got
    print("ET08h locations shifted, stripe, MBR and GPT agree",flush=True)

if __name__=="__main__":
    if not __debug__ or os.getuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1" or os.getenv("DRE_PRIVATE_MOUNT")!="1":
        raise SystemExit("use a private remote lab")
    exe=Path(sys.argv[1]).resolve()
    for block in (1024,2048,4096):
        for kind in ("inline","inline-large","inline-old"):
            raw,truth=make(block,kind)
            checks(exe,raw,truth,block,kind)
            if block==4096 and kind=="inline":controls(exe,raw,truth)
    if os.getenv("DRE_INODE_REFERENCE"):print("ET08h reference 99 records agree")
