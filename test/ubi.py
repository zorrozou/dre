"""UBI v1 in disposable regular files. Never attaches a volume."""
import hashlib
import json
import os
from pathlib import Path
from random import Random
import struct
import sys
from tempfile import TemporaryDirectory
import zlib

from acceptance import cli, digest, record
from ext4 import tool
from jffs2 import mini, published
from nand import capture, mark, maps
from parity import fingerprint
from storage import storage_job

P,V,D=32768,512,1024
L=P-D
GEN=0x124217
LAYOUT=0x7fffefff
ARGS=["--driver","jffs2","--include-live"]


def crc(b):
    return zlib.crc32(b)^0xffffffff


def seal(b):
    return b+struct.pack(">I",crc(b))


def table(name=b"files",kind=2,reserve=3,marker=0,alignment=1):
    row=struct.pack(">IIIBBH",reserve,alignment,L%alignment,kind,marker,len(name))+name
    return b"".join(seal(row.ljust(168,b"\0")) if i==4 else seal(bytes(168)) for i in range(128))


def peb(block,data,kind=2,move=False,seq=0,used=3,volume=4,pad=0):
    ec=seal(struct.pack(">IB3xQIII",0x55424923,1,11,V,D,GEN).ljust(60,b"\0"))
    size,ck=(len(data),crc(data)) if kind==2 or move else (0,0)
    vid=seal(struct.pack(">I4BII4xIIII4xQ",0x55424921,1,kind,move,5 if volume==LAYOUT else 0,volume,block,
                         size,used if kind==2 else 0,pad,ck,seq).ljust(60,b"\0"))
    assert len(data)<=L-pad
    return ec.ljust(V,b"\xff")+vid.ljust(D-V,b"\xff")+data.ljust(L,b"\xff")


def image(raw=None,kind=2,alignment=1,rows=None):
    if raw is None:
        raw=mini()[0]
    unit=L-L%alignment
    n=(len(raw)+unit-1)//unit
    rows=rows or table(kind=kind,reserve=n,alignment=alignment)
    blocks=[peb(i,rows,kind=1,volume=LAYOUT) for i in (0,1)]
    blocks.extend(peb(i,raw[i*unit:(i+1)*unit],kind,used=n,pad=L-unit) for i in range(n))
    return blocks


def graph(root,src,size=65536,vol="files",unit=P,io=512,gen=GEN,marks=None,gap=None):
    if marks is not None:
        g=capture(root,src,b"x"*(16*len(src)//io),io,unit//io,marks=marks)
    else:
        path=root/"disk"
        path.write_bytes(src)
        path.chmod(0o400)
        g=dict(members=[dict(id="disk",path=str(path))],views=[],target="disk")
    if gap is not None:
        g["members"][0]["gaps"]=[dict(offset=gap,length=1)]
    cfg=dict(erase_size=unit,min_io=io,volume=vol,image_seq=gen)
    g["views"].append(dict(id="vol",kind="ubi",inputs=[g["target"]],length=size,ubi=cfg))
    g["target"]="vol"
    return g


def trial(exe,blocks,opts=ARGS,want=None,**kw):
    with TemporaryDirectory() as d:
        root=Path(d)
        spec=graph(root,b"".join(blocks),**kw)
        r,b=storage_job(exe,root,spec,opts)
        if want is not None:
            fingerprint(root,r,want)
        assert len(r["ubi"])==1 and len(r["ubi"][0]["maps_sha256"])==64
        return r,b


def fault(b,off,fix=None):
    x=bytearray(b)
    x[off]^=1
    if fix is not None:
        x[fix:fix+64]=seal(x[fix:fix+60])
    return bytes(x)


def basic(exe):
    from jffs2 import lzo_nodes
    for endian in ("<",">"):
        new,body=lzo_nodes(endian)
        raw=new.image()
        blocks=image(raw)
        for seq in (blocks,blocks[::-1]):
            # Bind a page observation to compressed input bytes through
            # a relocated UBI entry and a packed NAND capture.
            k=seq.index(blocks[2])
            ix=k*(P//512)+(D+new.pos["new"]+68)//512
            result,out=trial(exe,seq,marks=[mark("main",ix,"corrected")],want=raw)
            assert sorted(out)==sorted([body,b"Y"*1024])
            item=next(x for x in result["candidates"] if x["file"]["key"]["object"]=="2")
            evidence=item["content"][1]["decoding"]
            assert evidence["codec"]=="lzo1x"
            assert any(x["condition"]=="corrected" and x["observation"]==f"report-main-{ix}" for x in maps(evidence))
    print("UBI LZO both byte orders with two block permutations, NAND observations in segment evidence")
    img,expected,n=mini()
    blocks=image()
    for order in ([0,1,2,3,4],[4,3,2,1,0],[3,1,4,0,2]):
        r,b=trial(exe,[blocks[i] for i in order],want=img)
        assert published(r,b)==expected and len(b)==17
        p=r["ubi"][0]
        assert p["type"]=="static" and p["mapped"]==3 and p["missing"]==0 and p["volume_id"]==4
        assert p["good_tables"]==[order.index(0),order.index(1)]
        x=next(q for q in r["candidates"] if q["file"]["key"]["object"]=="3")
        assert x["content"][1]["mapping"]["record"]==order.index(2)*P+V
    free=b"\xff"*P
    r,b=trial(exe,[free,blocks[0][:64]+free[64:],*blocks],want=img)
    assert p["reserved_blocks"]==3 and r["ubi"][0]["free_blocks"]==2
    for damaged,missing in [([fault(blocks[0],D+10),*blocks[1:]],None),(blocks,D+5)]:
        r,b=trial(exe,damaged,gap=missing,want=img)
        assert r["ubi"][0]["good_tables"]==[1] and r["ubi"][0]["bad_tables"]==[0]
    r,b=trial(exe,[*blocks,Random(20).randbytes(P)],marks=[mark("block",5,"bad"),mark("main",130,"corrected")],want=img)
    assert published(r,b)==expected and r["ubi"][0]["bad_blocks"]==1 and r["coverage"]["corrected"]==512
    assert any(x["observation"]=="report-main-130" for x in maps(r["candidates"]) if x["condition"]=="corrected")
    print("UBI static, three orders, two table failures, 17 JFFS2 files, 2 empty, 1 marked bad and 1 corrected page")
    unit=L-L%4096
    raw=(bytes(unit-27)+record()).ljust(unit*2,b"@")
    blocks=image(raw,kind=1,alignment=4096)
    opts=["--driver","lucene"]
    r,b=trial(exe,blocks,opts,want=raw,size=len(raw))
    assert b==[record()] and r["ubi"][0]["logical_block_size"]==unit
    assert len(r["candidates"][0]["content"])==2
    for i in (2,3):
        r,b=trial(exe,blocks[:i]+blocks[i+1:],opts,size=len(raw))
        assert not b and r["coverage"]["missing"]==unit
        assert r["summary"]["gaps"]==[dict(offset=(i-2)*unit,length=unit)]
    r,b=trial(exe,blocks,opts,size=len(raw),gap=2*P+D+29)
    assert b==[record()] and r["summary"]["gaps"]==[dict(offset=29,length=1)]
    print("UBI dynamic alignment 4096, two logical spans, isolated gaps, no erased fill")


def copies(exe):
    raw,expected,_=mini()
    blocks=image()
    fresh=peb(0,raw[:L],move=True,seq=82)
    failed=fault(fresh,D+64)
    wrong=fault(peb(0,raw[:L],seq=82),D+64)
    for moved,off,state in [(fresh,None,"selected"),(failed,None,"reverted"),(wrong,None,"unavailable"),
                        (blocks[2],None,"conflict"),(fresh,D+25,"unavailable")]:
        for last in (False,True):
            physical=5 if last else 2
            stack=blocks+[moved] if last else [*blocks[:2],moved,*blocks[2:]]
            r,b=trial(exe,stack,["--driver","lucene"],gap=physical*P+off if off else None,
                      want=raw if state in ("selected","reverted") else None)
            p=r["ubi"][0]
            decision=p["decisions"][0]
            assert decision["result"]==state and len(decision["copies"])==2
            chosen=[x["physical"] for x in decision["copies"] if x.get("selected")]
            if state=="selected":
                assert chosen==[physical]
            elif state=="reverted":
                assert chosen==[2 if last else 3] and p["reverted"]==1
                r,b=trial(exe,stack)
                x=next(q for q in r["candidates"] if q["file"]["key"]["object"]=="3")
                assert published(r,b)==expected and x["content"][1]["mapping"]["kind"].endswith("-reverted")
            else:
                assert not chosen and r["summary"]["gaps"]==[dict(offset=0,length=L)]
    print("UBI 10 ordered duplicate cases, complete move, failed move, ordinary damage, missing proof, tied order")


def rejected(exe,blocks,**extra):
    with TemporaryDirectory() as d:
        root=Path(d)
        spec=graph(root,b"".join(blocks),**extra)
        work,out=root/"work",root/"out"
        work.mkdir()
        out.mkdir()
        config=root/"graph.json"
        config.write_text(json.dumps(spec))
        args=["plan","--storage",config,"--work",work,"--output",out,*ARGS]
        if extra.get("io")==3 or extra.get("unit")==65536 or extra.get("vol")=="":
            cli(exe,*args,fail=True)
        else:
            p=cli(exe,*args)
            plan=root/"plan.json"
            plan.write_text(json.dumps(p))
            cli(exe,"run","--plan",plan,"--approve",p["id"],fail=True)
        assert not list(out.iterdir())


def invalid(exe):
    a,b,c,d,e=image()
    n=0
    for k in (0,4,6,8,19,23,24,29,61,V,V+4,V+5,V+6,V+7,V+11,V+12,V+16,V+22,V+25,V+31,V+36,V+48,V+63):
        rejected(exe,[a,b,fault(c,k,None if k in (61,V+6,V+63) else (0 if k<64 else V)),d,e])
        n+=1
    bad=[peb(1,table(name=b"different"),kind=1,volume=LAYOUT),
         fault(b,D+4)]
    groups=[
        [a,bad[0],c,d,e],[fault(a,D+80),bad[1],c,d,e],
        [a,b,a,c,d,e],[c,d,e],[a,b,c,d],[a,b,c,c,c,d,e],
        [a,b,c,d,e,fault(b"\xff"*P,D)],[a,b,c,d,e,c[:64]+b"\xff"*(D-64)+c[D:]],
        [a,b,c,d,fault(e,63)],[a,b,fault(c,V+61),d,e],
        image(rows=table(marker=1)),image(rows=table(reserve=1)),image(rows=table(kind=1)),
        image(rows=table(alignment=7)),image(rows=table(name=b"a\0b"))]
    for g in groups:
        rejected(exe,g)
        n+=1
    for spec in [dict(io=3),dict(unit=65536),dict(size=65537),dict(size=65535),dict(vol=""),dict(vol="other"),
                 dict(gen=GEN+1),dict(gap=4),dict(gap=P+V+6),dict(gap=2*P+V+4),
                 dict(marks=[mark("main",0,"uncorrectable")])]:
        rejected(exe,image(),**spec)
        n+=1
    print("UBI rejected",n,"header, agreement, identity, length, update or capture faults")


def native(exe):
    with TemporaryDirectory() as d:
        root=Path(d)
        tree=root/"tree"
        tree.mkdir()
        (tree/"item").write_bytes(Random(61).randbytes(31978))
        app=root/"app.ubifs"
        manifest=root/"manifest"
        dest=root/"two.ubi"
        for sub in (512,2048):
            leb=131072-(2048 if sub==512 else 4096)
            static=bytearray(Random(77).randbytes(255917))
            at=leb-47
            static[at:at+len(record())]=record()
            (root/"static").write_bytes(static)
            tool("mkfs.ubifs","-m","2048","-e",leb,"-c","48","-x","zlib","-r",tree,"-o",app)
            manifest.write_text(f"""[root]
mode=ubi
image={app}
vol_id=5
vol_type=dynamic
vol_name=app
vol_size={leb*48}
[other]
mode=ubi
image={root/'static'}
vol_id=7
vol_type=static
vol_name=other
""")
            tool("ubinize","-p","128KiB","-m","2048","-s",sub,"-Q","0x241213","-e",7,"-o",dest,manifest)
            data=dest.read_bytes()
            opt=dict(unit=131072,io=2048,gen=0x241213)
            opts=["--driver","lucene"]
            r,b=trial(exe,[data],opts,want=static,size=len(static),vol="other",**opt)
            p=r["ubi"][0]
            assert b==[record()] and p["volume_id"]==7 and p["length"]==len(static) and p["vid_offset"]==sub
            assert p["mapped"]==(2 if sub==512 else 3) and p["logical_block_size"]==leb
            assert p["length"]%leb==(126893 if sub==512 else 1965)
            with TemporaryDirectory() as j:
                base=Path(j)
                spec=graph(base,data,vol="app",size=48*leb,**opt)
                r,b=storage_job(exe,base,spec,opts)
                p=r["ubi"][0]
                stored=app.read_bytes()
                n=len(stored)
                assert not b and p["volume_id"]==5 and p["reserved_blocks"]==48
                assert r["coverage"]["direct"]==n and r["coverage"]["missing"]==48*leb-n
                assert p["mapped"]*p["logical_block_size"]==n
                state=json.loads((base/"work"/("job-"+r["summary"]["job_id"])/"state.json").read_text())["body"]
                lost=struct.pack(">QQ",n,48*leb-n)
                assert state["source_digest"]==digest(hashlib.sha256(stored).digest()+hashlib.sha256(lost).digest())
            print("UBI native subpage",sub,"static 255917 bytes, record across blocks; dynamic",n,"bytes,",p["missing"],"unassigned")
            dest.unlink()
            app.unlink()


def replay(exe):
    raw,expected,_=mini()
    blocks=image()
    changed=[*blocks[:2],blocks[3],blocks[2],blocks[4]]
    with TemporaryDirectory() as d:
        root=Path(d)
        spec=graph(root,b"".join(blocks))
        r,b=storage_job(exe,root,spec,[*ARGS,"--save-index"])
        assert published(r,b)==expected
        one=json.loads((root/"plan.json").read_text())
        key=r["summary"]["index_id"]
        work,out=root/"work",root/"out"
        cfg=root/"storage.json"
        cfg.write_text(json.dumps(spec))
        def fresh(*extra):
            p=cli(exe,"plan","--storage",cfg,"--work",work,"--output",out,*ARGS,*extra)
            plan=root/(p["id"]+".json")
            plan.write_text(json.dumps(p))
            return p,("--plan",plan,"--approve",p["id"])
        def query(p):
            return cli(exe,"query","--work",work,"--job",p["id"])
        reused,auth=fresh("--from-index",key)
        cli(exe,"run",*auth)
        old=query(reused)
        assert old["summary"]["reused_index"]==key and old["ubi"]==r["ubi"]
        disk=root/"disk"
        st=disk.stat()
        disk.chmod(0o600)
        disk.write_bytes(b"".join(changed))
        disk.chmod(0o400)
        os.utime(disk,ns=(st.st_atime_ns,st.st_mtime_ns))
        assert disk.stat().st_ino==st.st_ino and disk.stat().st_mtime_ns==st.st_mtime_ns
        cli(exe,"resume","--plan",root/"plan.json","--approve",one["id"],fail=True)
        cli(exe,"resume",*auth,fail=True)
        assert query(reused)==old
        p,bad=fresh("--from-index",key,"--object","3")
        cli(exe,"run",*bad,fail=True)
        assert not (out/("job-"+p["id"])).exists()
        freshjob,auth=fresh("--object","3")
        cli(exe,"run",*auth)
        after=query(freshjob)
        fingerprint(root,after,raw)
        assert after["ubi"]!=r["ubi"] and after["summary"]["written"]==7000
        assert after["receipts"][0]["sha256"]==digest(expected["second.bin"])
    print("UBI reordered mappings with identical bytes, inode, length and mtime invalidate previous job and index")


if __name__=="__main__":
    if os.geteuid()==0 or not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1":
        raise RuntimeError("use isolated remote lab")
    exe=Path(sys.argv[1]).resolve()
    basic(exe)
    copies(exe)
    replay(exe)
    invalid(exe)
    if os.getenv("DRE_FLASH")=="1":
        native(exe)
