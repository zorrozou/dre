"""Earlier ordinary JBD2 identity followed by controlled fast commits."""
import os
from pathlib import Path
import struct
import sys
import tempfile

from acceptance import cli
from active import pin
from extentdigest import flags
from extmeta import crc, fix_inode, fix_super, inode, inode_seed, put16, put32, seed, u16, u32
from fastcommit import commit, mk, named, seal, tag, METHOD
from formerlog import log_blocks
from indexed import deny
from journalring import be, put
from restart import Job as Restart, compare
from selectfiles import Job
from storage import striped


HEAD=b"U"*60
BEFORE=b"B"*60+b"s"*20
AFTER=HEAD+b"s"*20
LIVE=b"still linked"
TID=0xffffffff


def extent(at,count,place):
    return struct.pack("<IHHI",at,count,0,place)


def add(n,at,count,place):
    return tag(1,struct.pack("<I",n)+extent(at,count,place))


def remove(n,at,count):
    return tag(2,struct.pack("<III",n,at,count))


def update(x,n,*,prefix=None,regions=None,leaf=None,size=None,blocks=None,short=False,fault=""):
    tmp=bytearray(x[inode(x,n):inode(x,n)+256])
    if prefix is not None:
        assert len(prefix)==60
        tmp[40:100]=prefix
    if regions is not None:
        tmp[40:100]=(struct.pack("<HHHHI",0xf30a,len(regions),4,0,0)+b"".join(regions)).ljust(60,b"\0")
    if leaf is not None:
        tmp[40:100]=struct.pack("<HHHHIIQ",0xf30a,1,4,1,0,0,leaf).ljust(60,b"\0")
    if size is not None:
        put32(tmp,4,size)
    if blocks is not None:
        put32(tmp,28,blocks*(2<<u32(x,1048)))
    if fault=="generation":
        tmp[100]^=1
    if fault=="birth":
        tmp[144]^=1
    put16(tmp,124,0)
    put16(tmp,130,0)
    c=crc(tmp,crc(struct.pack("<II",n,u32(tmp,100)),seed(x)))
    put16(tmp,124,c&65535)
    put16(tmp,130,c>>16)
    if fault=="crc":
        tmp[124]^=1
    return tag(6,struct.pack("<I",n)+tmp[:160 if short else 256])


class Prior:
    def __init__(self,b,depth=0):
        self.b=b
        self.depth=depth
        data=b"A"*b+b"B"*b+b"C"*b
        if depth:
            data=(b"R"*b+bytes(b))*(depth-1)+b"T"*b
        self.original=data
        x=mk(b,{"alpha":BEFORE,"beta":data,"gamma":b"G"*(2*b),"delta":LIVE})
        self.slots=log_blocks(x)
        first=u32(x,1044)
        self.gdt=first+1
        self.bitmap=u32(x,self.gdt*b)
        self.imap=u32(x,self.gdt*b+4)
        self.root=u32(x,inode(x,2)+60)
        self.files={}
        pos=self.root*b
        while pos<(self.root+1)*b-12:
            size=u16(x,pos+4)
            assert size>=8
            self.files[bytes(x[pos+8:pos+8+x[pos+6]])]=u32(x,pos)
            pos+=size
        self.a=self.files[b"alpha"]
        self.n=self.files[b"beta"]
        self.g=self.files[b"gamma"]
        self.ai=inode(x,self.a)
        self.i=inode(x,self.n)
        self.gen=u32(x,self.i+100)
        self.gblock=u32(x,inode(x,self.g)+60)
        assert u32(x,self.ai+32)==0x10000000
        assert u16(x,self.i+46)==int(depth>4)
        assert u16(x,self.i+42)==(4 if depth==4 else 1)
        self.leaf=u32(x,self.i+56) if depth>4 else None
        self.place=u32(x,self.i+60) if depth<=4 else u32(x,self.leaf*b+20)
        bits=x[self.bitmap*b:(self.bitmap+1)*b]
        self.free=next(i*8+first for i,v in enumerate(bits) if v==0)
        put32(x,1120,u32(x,1120)|4)
        fix_super(x)
        off=self.slots[0]
        h=x[off:off+b]
        put(h,40,0x33)
        h[80]=4
        pin(h,1,TID)
        self.header=h
        self.first=be(h,16)-be(h,84)+1
        self.x=x

    def image(self,kind="same",fault=""):
        x=self.x.copy()
        b,a,n=self.b,self.a,self.n
        base=self.place
        f=self.free
        to=self.gblock if fault=="live-add" else f
        source=self.original
        alpha=AFTER
        short=fault=="prefix"
        changes=[[update(x,a,prefix=b"P"*60,short=short,fault=fault)],
                 [update(x,a,prefix=HEAD,short=short)]]
        if fault=="short-crc":
            changes[0]=[update(x,a,prefix=b"P"*60,short=True,fault="crc")]
        if fault=="conflict":
            put32(x,inode(x,self.g)+60,base)
            fix_inode(x,self.g)
        if fault=="sibling":
            x[self.ai+124]^=1
            changes=[]
        if fault=="links":
            put16(x,self.ai+26,2)
            fix_inode(x,a)
            changes=[]
        if fault=="plain":
            changes=[]
            alpha=BEFORE
        if fault=="rename":
            changes.append([named(4,a,b"then"),named(5,a,b"alpha")])
        data=bytes((k*73+5)%251+1 for k in range(2*b))
        x[f*b:(f+2)*b]=data
        if kind=="punch":
            source=source[:b]+bytes(b)+source[2*b:]
            changes.append([remove(n,1,1),add(n,2,1,base+2),
                            update(x,n,regions=[extent(0,1,base),extent(2,1,base+2)],blocks=2,short=True)])
        if kind=="truncate":
            source=source[:b-7]
            changes.append([add(n,0,1,base),remove(n,1,0x7fffffff),remove(n,0x80000000,0x7fffffff),
                            update(x,n,size=len(source),regions=[extent(0,1,base)],blocks=1,short=True)])
        if kind=="replace":
            source=data[:b+159]
            changes.append([add(n,0,2,to),remove(n,2,0x7fffffff),
                            update(x,n,size=len(source),regions=[extent(0,2,to)],blocks=2,short=True)])
        if kind=="append":
            source+=data[:b+67]
            for i in (0,1):
                size=3*b+b//2 if not i else len(source)
                changes.append([add(n,3+i,1,to+i),update(x,n,size=size,blocks=4+i,
                    regions=[extent(0,3,base),extent(3,1+i,to+int(fault=="root"))],short=True)])
        if kind=="extend-tree":
            assert self.depth==6
            source+=data[:b//2]
            changes.append([add(n,11,1,to),update(x,n,size=len(source),blocks=8,short=True)])
        if kind=="split":
            assert self.depth==4
            source+=bytes(b)+data[:b]
            changes.append([add(n,8,1,to),update(x,n,size=len(source),blocks=6,leaf=f+2,short=True)])
        if fault=="unclosed":
            changes.append([add(n,3,1,f)])
        if fault=="length":
            changes.append([update(x,n,size=3*b-4,short=True)])
        if fault=="counts":
            changes.append([update(x,n,blocks=8,short=True)])
        if fault=="overlap":
            changes.append([add(n,0,1,base),remove(n,0,1),update(x,n,short=True)])
        ua=named(5,a,b"then" if fault=="rename" else b"alpha",11 if fault=="parent" else 2)
        if fault=="same-seal":
            changes[-1].append(ua)
        elif fault=="linked":
            changes.append([named(4,a,b"kept"),ua])
        else:
            changes.append([ua])
        if fault=="after":
            changes.append([update(x,a,prefix=HEAD)])
        if fault=="reuse":
            from fastcommit import node
            newer=node(x,a,991,LIVE)
            changes+=[[newer,named(3,a,b"current"),newer],[named(5,a,b"current")]]
        if fault=="later-block":
            changes.append([add(self.g,2,1,base)])
        changes.append([named(5,n,b"beta")])
        pages={self.bitmap,self.imap,self.gdt,self.root,self.ai//b,self.i//b,inode(x,self.g)//b}
        if fault=="no-name":
            pages.remove(self.root)
        if fault=="no-table":
            pages.remove(self.i//b)
        if fault=="no-bitmap":
            pages.remove(self.imap)
        if self.leaf:
            pages.add(self.leaf)
            if fault=="bad-leaf":
                x[self.leaf*b+b-1]^=1
        if fault in ("recorded","error"):
            pages.add(1024//b)
            put16(x,1082,3)
            put32(x,1428,int(fault=="recorded"))
            fix_super(x)
        records=[self.header,*commit(x,TID,sorted(pages))]
        if fault in ("recorded","error"):
            x[1024:2048]=self.x[1024:2048]
        for i,row in enumerate(records):
            pos=self.slots[i]
            x[pos:pos+b]=row
        if fault=="stale":
            x[self.ai:self.ai+256]=bytes(256)
            x[self.root*b:(self.root+1)*b]=bytes(b)
        if fault=="home-leaf":
            x[self.leaf*b]^=1
        if fault=="before":
            put16(x,1082,3)
            put32(x,1428,1)
            fix_super(x)
        if fault=="used-home":
            block=to-u32(x,1044)
            at=self.bitmap*b
            x[at+block//8]|=1<<(block%8)
            h=self.gdt*b
            c=crc(x[at:at+u32(x,1056)//8],seed(x))
            put16(x,h+24,c&65535)
            put16(x,h+56,c>>16)
            put16(x,h+30,0)
            put16(x,h+30,crc(x[h:h+64],crc(bytes(4),seed(x)))&65535)
        for i,events in enumerate(changes):
            p=self.slots[self.first+i]
            x[p:p+b]=seal(b,events,0,head=i==0,old=short)
        return bytes(x),[alpha,source]


def check(p,raw,want,r,bodies):
    assert sorted(bodies)==sorted(want),(list(map(len,bodies)),r["filesystems"])
    rows={c["id"]:c for c in r["candidates"]}
    for rec,b in zip(r["receipts"],bodies,strict=True):
        c=rows[rec["candidate_id"]]
        assert c["version"].startswith("replay-fc-prior-")
        obj=c["file"]
        assert not any(link.get("proven") for link in obj["links"])
        assert any(e["check"]=="ext4 fast commit" and "transaction 4294967295" in e["reason"] for e in c["evidence"])
        for run in obj["runs"]:
            i=run["offset"]
            end=i+run["length"]
            if run["state"]=="known_zero":
                assert b[i:end]==bytes(run["length"])
            else:
                k=run["physical"]
                assert run["state"]=="data" and raw[k:k+run["length"]]==b[i:end]
                if b==AFTER:
                    assert k//p.b*p.b in p.slots[p.first:]


def upgrade(exe,older,raw,want):
    with tempfile.TemporaryDirectory() as tmp:
        root=Path(tmp)
        job=Job(exe,root,"ext4",raw)
        ids, versions = [], []
        for owner,other,version in ((older,exe,"14"),(exe,older,"16")):
            job.exe=owner
            r,none=job.run(*METHOD,"--list-only","--save-index")
            versions.append(r["filesystems"][0]["driver"]["version"])
            assert not none and versions[-1] == version
            key=r["summary"]["index_id"]
            ids.append(key)
            job.exe=other
            cli(other,"resume","--plan",root/"plan","--approve",r["summary"]["job_id"],fail=True)
            deny(job,*METHOD,"--from-index",key)
            job.exe=owner
            report,bodies=job.run(*METHOD,"--from-index",key)
            assert report["summary"]["reused_index"]==key
            assert sorted(bodies)==(sorted(want) if owner==exe else [])
        assert ids[0]!=ids[1]
    print(f"ET05b.5 ext4 {versions[0]}/{versions[1]} both reject other plans and indexes, own index matches each revision",flush=True)


def controls(exe,p,tree):
    only_b=("crc","generation","birth","short-crc","sibling","links","same-seal","linked","after","parent")
    only_a=("live-add","conflict","root","counts","length","overlap","used-home","later-block","unclosed")
    refused=("no-bitmap","no-table","no-name","before","error")
    all_cases=only_b+only_a+refused+("prefix","plain","stale","rename","recorded","reuse")
    for fault in all_cases:
        x,want=p.image("append" if fault in ("live-add","root","used-home") else "same",fault)
        keep=want[1:] if fault in only_b else want[:1] if fault in only_a else [] if fault in refused else want
        if fault=="reuse":
            keep=[*want,LIVE]
        elif fault=="prefix":
            keep=[HEAD,want[1]]
        with tempfile.TemporaryDirectory() as tmp:
            job=Job(exe,Path(tmp),"ext4",x)
            r,b=job.run(*METHOD,"--allow-partial")
            assert sorted(b)==sorted(keep),(fault,list(map(len,b)),r["filesystems"])
            if fault=="prefix":
                part,=[c for c in r["candidates"] if c["grade"]=="partial"]
                assert part["readable"]==60 and part["file"]["size"]==80
                assert part["file"]["runs"][-1]["state"]=="missing"
                _,b=job.run(*METHOD)
                assert b==want[1:]
            if fault=="recorded":
                assert any(e["result"]=="warning" for e in r["filesystems"][0]["issues"])
            if fault=="rename":
                assert {link["path"] for c in r["candidates"] for link in c["file"]["links"]}=={"then","beta"}
            if fault=="reuse":
                assert {c["file"]["key"]["generation"] for c in r["candidates"] if c["file"]["key"]["object"]==str(p.a)}=={"0","991"}
            if fault in only_a+refused:
                _,found=job.run(*METHOD,*flags(p.n,p.gen,want[1]))
                assert found==(want[1:] if fault=="later-block" else []),fault
    for fault in ("bad-leaf","home-leaf"):
        x,want=tree.image("extend-tree",fault)
        with tempfile.TemporaryDirectory() as tmp:
            _,b=Job(exe,Path(tmp),"ext4",x).run(*METHOD)
            assert b==want[:1],fault
    print("ET05b.5",len(all_cases)+2,"controls, hard links, reused slot, prefix, bitmap, competing owner and damaged tree",flush=True)


def restart(exe,p,x,want):
    with tempfile.TemporaryDirectory() as tmp:
        root=Path(tmp)
        spec=striped(root,b"a"*513+x+b"b"*((4<<20)-513),1<<20,4)
        ref=None
        for stage in ("direct","probe","filesystem-batch","validated","reserved","writing","intent","published"):
            job=Restart(exe,Path(os.environ["DRE_RESTART_TEST"]),root/stage,spec,("--driver","ext4"))
            plan=job.plan(*METHOD,"--read",f"513:{len(x)}")
            if stage=="direct":
                job.call("run",plan)
            else:
                job.stop(plan,stage)
                job.call("resume",plan)
            r=job.report(plan)
            check(p,x,want,r,job.files(plan,r))
            if ref is None:
                ref=r
            compare(r,ref)
            job.call("resume",plan)
            compare(job.report(plan),ref)
    print("ET05b.5 four sources offset 513, seven exits and repeated resume, ordinary and fast updates",flush=True)


def main(exe):
    cases=count=size=0
    for bs in (1024,2048,4096):
        regular=Prior(bs)
        tree=Prior(bs,6)
        split=Prior(bs,4)
        for p,kinds in ((regular,("same","append","replace","truncate","punch")),
                        (tree,("extend-tree",)),(split,("split",))):
            for kind in kinds:
                x,want=p.image(kind)
                with tempfile.TemporaryDirectory() as tmp:
                    job=Job(exe,Path(tmp),"ext4",x)
                    r,b=job.run(*METHOD)
                    check(p,x,want,r,b)
                    cases+=1
                    count+=len(b)
                    size+=sum(map(len,b))
                    _,found=job.run(*METHOD,*flags(p.n,p.gen,want[1]))
                    assert found==want[1:]
                    if kind!="same":
                        _,old=job.run(*METHOD,*flags(p.n,p.gen,p.original))
                        assert not old
                    _,other=job.run(*METHOD,"--directory","beta")
                    assert not other
        print("ET05b.5 through",bs,cases,"layouts",count,"files",size,"bytes, original addresses, matches and old digests",flush=True)
    controls(exe,regular,tree)
    x,want=regular.image("append")
    restart(exe,regular,x,want)
    if os.getenv("DRE_BEFORE_FAST_HISTORY"):
        upgrade(exe,Path(os.environ["DRE_BEFORE_FAST_HISTORY"]).resolve(),x,want)


if __name__=="__main__":
    main(Path(sys.argv[1]).resolve())
