"""Replacement volumes. Recovery still requires old metadata and a digest."""
import json
import os
from pathlib import Path
import struct
import subprocess
import sys
import tempfile
import uuid

from acceptance import cli,digest
from ext4 import CURRENT_EXT4
from extmeta import block_size, crc, fix_super, inode, put16, put32, seed, u16, u32
from extentdigest import MAGIC,actual,create,expected,flags,inspect,note
from formerlog import ASSUME,args,header
from selectfiles import Job
from restart import Job as Restart, compare
from storage import striped
from xfsdevices import require_lab,write_at

LAYOUTS = ("xfs-4","xfs-2","ext4-log","ext4-1024","ext4-2048","ext4-lazy","ext4-bigalloc")


def replace_volume(raw,layout):
    require_lab()
    with tempfile.TemporaryDirectory() as tmp:
        image = Path(tmp)/"raw"
        with image.open("xb") as w:
            w.write(raw)
            if layout.startswith("xfs"):
                w.truncate(384<<20)
        assert image.is_file() and not image.is_symlink()
        if layout.startswith("xfs"):
            command = ["mkfs.xfs","-q","-f","-K","-s","size=512","-b","size=4096","-d","agcount="+layout[-1]]
        else:
            mode = layout.split("-")[1]
            bs = int(mode) if mode.isnumeric() else 4096
            features = ["metadata_csum","64bit","^sparse_super2"]
            options = []
            if mode!="log":
                features.extend(["^has_journal","^orphan_file"])
            if mode=="bigalloc":
                features.append("bigalloc")
                options = ["-C","16384"]
            if mode in ("1024","2048","lazy"):
                group = {"1024":"6144","2048":"3072","lazy":"2048"}[mode]
                options = ["-g",group]
            command = ["mkfs.ext4","-q","-F","-b",str(bs),"-I","256","-O",",".join(features),
                       "-E","nodiscard,lazy_itable_init=1,lazy_journal_init=0",*options]
        p = subprocess.run([*command,image],capture_output=True,timeout=90)
        assert p.returncode==0,p.stderr[-420:]
        return image.read_bytes()


def origin():
    before,after,ids = create(4096)
    no = ids["stream"]
    body = expected(4096,"stream")
    where,gen = actual(before,no,body)
    changed = bytearray(after)
    for p in where.values():
        changed[p:p+4096] = b"!"*4096
    old = str(uuid.UUID(bytes=before[1128:1144]))
    return bytes(changed),old,flags(no,gen,body),body


def verify(exe,raw,old,target,body):
    for name in LAYOUTS:
        image = replace_volume(raw,name)
        fmt = name.split("-")[0]
        opts = args(old,fmt,ASSUME)+target
        r = inspect(exe,image,opts,body)
        [fs] = r["filesystems"]
        [finding] = [x for x in fs["issues"] if x["check"]=="current allocation history"]
        assert finding["result"]=="unknown" and "independent" in finding["reason"]
        assert "prefer verified" in note(r)
        if name=="ext4-bigalloc":
            assert "16384-byte units" in finding["reason"]
        if name=="ext4-lazy":
            assert "0 uninitialized" not in finding["reason"]
        if name=="ext4-log":
            assert "empty initialized journal" in finding["reason"]
        print("ET06b.5",name,len(body),finding["reason"],flush=True)


def variants(exe,raw,old,target,name):
    image = replace_volume(raw,name)
    fmt = name.split("-")[0]
    opts = args(old,fmt,ASSUME)+target
    pages,_,_ = header(raw)
    count = 0
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        j = Job(exe,root,"ext4",image)
        source = root/"source"
        def deny(description,patches=(),flags=opts,more=()):
            nonlocal count
            for at,b in patches:
                assert image[at:at+len(b)]!=b,description
                write_at(source,at,b)
            try:
                p = j.plan(*flags,*more)
                # A single invocation per variant is sufficient here.
                path = root/"plan"
                path.write_text(json.dumps(p))
                cli(exe,"run","--plan",path,"--approve",p["id"])
                r = cli(exe,"query","--work",j.work,"--job",p["id"])
                assert not r.get("receipts") and not r["summary"]["written"],(description,r["filesystems"][0])
                assert not list((j.out/("job-"+p["id"])).glob("*"))
                if description.endswith("cluster claimed"):
                    assert "does not confirm the entire prior log free" in str(r["filesystems"])
                count += 1
            finally:
                for at,b in patches:
                    write_at(source,at,image[at:at+len(b)])
        deny("no digest",flags=opts[:-2])
        deny("other digest",flags=opts[:-1]+(opts[-1][:-64]+"0"*64,))
        deny("foreign log gap",more=("--gap",f"{pages[0]}:1"))
        if fmt=="xfs":
            def be(data,pos,n=4):
                return int.from_bytes(data[pos:pos+n],"big")
            def page(pos,size,crcpos,field,value):
                b = bytearray(image[pos:pos+size])
                struct.pack_into(">I",b,field,value)
                put32(b,crcpos,0)
                put32(b,crcpos,crc(b)^0xffffffff)
                return pos,b
            bs = be(image,4)
            ag = be(image,84)
            bits = image[124]
            start = be(image,48,8)
            start = ((start>>bits)*ag+(start&((1<<bits)-1)))*bs
            length = be(image,96)*bs
            assert image[start:start+4]==bytes.fromhex("feedbabe") and not any(image[start+1024:start+length])
            for pos in (start+44,start+304,start+524,start+1024,start+length-1):
                deny(f"mkfs log byte {pos}",[(pos,bytes([image[pos]^1]))])
            deny("unreadable end",more=("--gap",f"{start+length-1}:1"))
            # Both trees must agree even for validly resealed leaf changes.
            for k in (16,20):
                leaf = be(image,512+k)*bs
                deny(f"tree {k} gap",more=("--gap",f"{leaf+63}:1"))
                deny(f"tree {k} relocated", [page(leaf,bs,52,56,be(image,leaf+56)+1)])
            deny("free total",[page(0,512,224,148,be(image,148)+1)])
            deny("group lsn",[page(512,512,216,212,12)])
        else:
            bs = block_size(image)
            start = (1+u32(image,1044))*bs
            width = u16(image,1278)
            assert width==64
            def descriptor(group,field,value,n=2):
                at = start+group*width
                row = bytearray(image[at:at+width])
                row[field:field+n] = value.to_bytes(n,"little")
                put16(row,30,0)
                put16(row,30,crc(struct.pack("<I",group)+row,seed(image))&65535)
                return at,row
            def sb(field,value,n=4):
                b = bytearray(image[1024:2048])
                b[field:field+n] = value.to_bytes(n,"little")
                put32(b,1020,crc(b[:1020]))
                return 1024,b
            deny("new volume mounted",[sb(52,1,2)])
            deny("missing current descriptor",more=("--gap",f"{start+10}:1"))
            deny("wrong current total",[sb(12,u32(image,1036)-1)])
            deny("contradictory free total",[descriptor(0,12,u16(image,start+12)+1)])
            deny("account overflow",[descriptor(0,44,1)])
            deny("metadata overlap",[descriptor(0,4,u32(image,start),4)])
            deny("inode counter",[descriptor(0,14,u16(image,start+14)-1)])
            if name=="ext4-log":
                inode8 = inode(image,8)
                first = u32(image,inode8+60)*bs
                assert image[first:first+4]==MAGIC
                for i in (24,48,64,1024,bs):
                    deny(f"initialized JBD2 {i}",[(first+i,bytes([image[first+i]^1]))])
                deny("lost journal byte",more=("--gap",f"{first+bs+42}:1"))
            if name=="ext4-lazy":
                group = pages[0]//(u32(image,1056)*bs)
                g = start+width*group
                assert u16(image,g+18)&2 and u16(image,g+12)>0
                deny("uninitialized does not balance",[descriptor(group,12,u16(image,g+12)-1)])
                deny("wrong uninitialized crc",[descriptor(group,24,55)])
                deny("lost allocation flag",[descriptor(group,18,u16(image,g+18)&~2)])
                deny("no inode flag",[descriptor(group,18,u16(image,g+18)&~1)])
            if name=="ext4-bigalloc":
                unit = 1024<<u32(image,1052)
                cpg = u32(image,1060)
                bitmap = u32(image,start)*bs
                deny("invalid units",[sb(28,12)])
                deny("inconsistent cluster count",[sb(36,cpg//2)])
                deny("loss of a cluster bit",more=("--gap",f"{bitmap+1}:1"))
                # The bit, both checksums and both free counters remain
                # internally consistent. An occupied cluster must veto even
                # an exact match for all target bytes.
                def occupied(pos):
                    offset = pos//unit
                    data = bytearray(image[bitmap:bitmap+cpg//8])
                    assert not data[offset//8]&(1<<(offset%8))
                    data[offset//8] |= 1<<(offset%8)
                    chk = crc(data,seed(image))
                    row = bytearray(image[start:start+64])
                    put16(row,12,u16(row,12)-1)
                    put16(row,24,chk&65535)
                    put16(row,56,chk>>16)
                    put16(row,30,0)
                    put16(row,30,crc(bytes(4)+row,seed(image))&65535)
                    return [(bitmap,data),(start,row),sb(12,u32(image,1036)-unit//bs)]
                deny("first old cluster claimed",occupied(pages[0]))
                deny("last old cluster claimed",occupied(pages[-1]))
        assert source.read_bytes()==image
    print("ET06b.5",name,count,"negative cases",flush=True)


def replay(exe,raw,old,target,body):
    worker = Path(os.environ["DRE_RESTART_TEST"])
    opts = args(old,"ext4")+target
    image = replace_volume(raw,"ext4-bigalloc")
    prior = os.environ.get("DRE_BEFORE_INITIAL")
    if prior:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            j = Job(prior,root,"ext4",image)
            for owner,other in ((prior,exe),(exe,prior)):
                j.exe = owner
                r,data = j.run(*opts)
                assert data==([body] if owner==exe else [])
                cli(other,"resume","--plan",root/"plan","--approve",r["summary"]["job_id"],fail=True)
            # The algorithm for non-target jobs did not change in ET06b.5.
            # ET05a.2 subsequently bumped both ext4 driver references.
            current = j.plan(*opts[:-2])
            j.exe = prior
            original = j.plan(*opts[:-2])
            if os.getenv("DRE_BEFORE_TERMINAL"):
                j.exe = Path(os.environ["DRE_BEFORE_TERMINAL"])
                assert original==j.plan(*opts[:-2])
            assert original["filesystems"]==[dict(name="ext4",version="13")]
            assert current["filesystems"]==[dict(name="ext4",version=CURRENT_EXT4)]
            assert original["current_filesystem"]==original["filesystems"][0]
            assert current["current_filesystem"]==current["filesystems"][0]
            assert original.pop("id")!=current.pop("id")
            for field in ("filesystems","current_filesystem"):
                original[field]=current[field]
            assert original==current
        print("ET06b.5 digest plans rejected both ways, only driver versions and plan ID changed for ordinary jobs",flush=True)
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        spec = striped(root,b"!"*513+image+b"!"*((4<<20)-513),1<<20,4)
        ref = None
        for stage in ("direct","listing-batch","validated","writing","published"):
            j = Restart(exe,worker,root/stage,spec,("--driver","ext4"))
            p = j.plan(*opts,"--read",f"513:{len(image)}")
            assert "+initial-allocation/1" in p["algorithm"]
            if stage=="direct":
                j.call("run",p)
            else:
                j.stop(p,stage)
                j.call("resume",p)
            r = j.report(p)
            assert j.files(p,r)==[body]
            if ref is None:
                ref = r
            compare(r,ref)
            j.call("resume",p)
            compare(j.report(p),ref)
    print("ET06b.5 four sources, offset 513 and four stops",flush=True)


def run(exe):
    require_lab()
    raw,old,target,body = origin()
    verify(exe,raw,old,target,body)
    replay(exe,raw,old,target,body)
    for name in ("xfs-4","ext4-log","ext4-lazy","ext4-bigalloc"):
        variants(exe,raw,old,target,name)


if __name__=="__main__":
    run(Path(sys.argv[1]).resolve())
